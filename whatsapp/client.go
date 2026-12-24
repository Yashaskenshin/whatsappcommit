package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/msfoundry/commit/alerts"
	"github.com/msfoundry/commit/store"

	_ "modernc.org/sqlite"
)

type Extractor interface {
	StartProcessingLoop(ctx context.Context)
}

type Client struct {
	db        *store.DB
	dataDir   string
	extractor Extractor

	mu           sync.RWMutex
	wa           *whatsmeow.Client
	container    *sqlstore.Container
	qrChan       chan string
	connected    bool
	appCtx       context.Context
	loopsStarted bool

	pendingMu      sync.Mutex
	pendingChoices []string // person names awaiting disambiguation

	alertPoller *alerts.Poller
}

func New(db *store.DB, dataDir string, extractor Extractor, appCtx context.Context) *Client {
	c := &Client{
		db:        db,
		dataDir:   dataDir,
		extractor: extractor,
		qrChan:    make(chan string, 5),
		appCtx:    appCtx,
	}
	c.alertPoller = alerts.NewPoller(db, c)
	return c
}

func (c *Client) AlertPoller() *alerts.Poller {
	return c.alertPoller
}

func (c *Client) HasSession() bool {
	container, err := c.getContainer()
	if err != nil {
		return false
	}
	devices, err := container.GetAllDevices(context.Background())
	if err != nil {
		return false
	}
	return len(devices) > 0
}

func (c *Client) IsConnected() bool {
	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()
	if client != nil {
		return client.IsLoggedIn()
	}
	return c.connected
}

func (c *Client) QRChannel() <-chan string {
	return c.qrChan
}

func (c *Client) Connect(ctx context.Context) error {
	container, err := c.getContainer()
	if err != nil {
		return fmt.Errorf("get container: %w", err)
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		return fmt.Errorf("get device: %w", err)
	}

	client := whatsmeow.NewClient(deviceStore, waLog.Noop)
	c.mu.Lock()
	c.wa = client
	c.mu.Unlock()

	client.AddEventHandler(c.handleEvent)

	if client.Store.ID == nil {
		qrChan, _ := client.GetQRChannel(ctx)
		if err := client.Connect(); err != nil {
			return fmt.Errorf("connect: %w", err)
		}
		for evt := range qrChan {
			if evt.Event == "code" {
				select {
				case c.qrChan <- evt.Code:
				default:
				}
			}
		}
	} else {
		if err := client.Connect(); err != nil {
			// Keep going: the loops below must run once the network is back.
			log.Printf("WhatsApp connect error: %v — retrying", err)
			go c.reconnect(client)
		}
	}

	c.mu.Lock()
	c.connected = client.IsLoggedIn()
	c.mu.Unlock()

	c.onLinked()
	c.startLoops(ctx)

	<-ctx.Done()
	client.Disconnect()
	return nil
}

func (c *Client) Login(ctx context.Context) (<-chan string, error) {
	container, err := c.getContainer()
	if err != nil {
		return nil, fmt.Errorf("get container: %w", err)
	}

	deviceStore := container.NewDevice()
	client := whatsmeow.NewClient(deviceStore, waLog.Noop)

	c.mu.Lock()
	c.wa = client
	c.mu.Unlock()

	client.AddEventHandler(c.handleEvent)

	qrCodes := make(chan string, 5)

	go func() {
		defer close(qrCodes)
		qrChan, _ := client.GetQRChannel(ctx)
		if err := client.Connect(); err != nil {
			log.Printf("connect error: %v", err)
			return
		}
		for evt := range qrChan {
			if evt.Event == "code" {
				select {
				case qrCodes <- evt.Code:
				default:
				}
			} else if evt.Event == "success" {
				c.mu.Lock()
				c.connected = true
				c.mu.Unlock()
				c.onLinked()
				c.startLoops(c.appCtx)
				return
			}
		}
	}()

	return qrCodes, nil
}

func (c *Client) handleEvent(rawEvt interface{}) {
	switch evt := rawEvt.(type) {
	case *events.Message:
		ctx := context.Background()
		if !c.tryInboxCapture(ctx, evt) {
			if !c.handleBotCommand(ctx, evt) {
				c.handleMessage(evt)
			}
		}
	case *events.HistorySync:
		go c.handleHistorySync(evt)
	case *events.Connected:
		log.Println("WhatsApp connected")
		c.mu.Lock()
		if c.wa != nil {
			c.connected = c.wa.IsLoggedIn()
		} else {
			c.connected = true
		}
		c.mu.Unlock()
		go func() {
			time.Sleep(3 * time.Second)
			c.backfillMissingNames(c.appCtx)
		}()
	case *events.Disconnected:
		log.Println("WhatsApp disconnected")
		c.mu.Lock()
		c.connected = false
		client := c.wa
		c.mu.Unlock()
		if client != nil {
			go c.reconnect(client)
		}
	}
}

func (c *Client) reconnect(client *whatsmeow.Client) {
	backoff := 5 * time.Second
	maxBackoff := 5 * time.Minute
	for {
		select {
		case <-c.appCtx.Done():
			return
		case <-time.After(backoff):
		}

		c.mu.RLock()
		current := c.wa
		c.mu.RUnlock()
		if current != client {
			return
		}

		log.Printf("attempting WhatsApp reconnect...")
		err := client.Connect()
		if errors.Is(err, whatsmeow.ErrAlreadyConnected) {
			return // whatsmeow's own auto-reconnect got there first
		}
		if err != nil {
			log.Printf("reconnect failed: %v", err)
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		log.Println("WhatsApp reconnected")
		return
	}
}

func (c *Client) handleMessage(evt *events.Message) {
	text := extractText(evt.Message)
	if text == "" {
		return
	}

	chatJID := evt.Info.Chat.String()
	if evt.Info.Chat.Server == types.BroadcastServer {
		return
	}
	senderJID := evt.Info.Sender.String()
	isGroup := evt.Info.Chat.Server == types.GroupServer
	if !c.db.ShouldProcessChat(chatJID, isGroup) {
		return
	}
	isFromMe := evt.Info.IsFromMe

	senderName := c.resolveSenderName(evt.Info.Sender, evt.Info.PushName)
	chatName := ""
	if isGroup {
		chatName = c.getChatName(evt.Info.Chat)
	} else if isFromMe {
		chatName = c.resolveChatDisplayName(chatJID)
	} else {
		chatName = senderName
	}

	msg := &store.Message{
		ID:         evt.Info.ID,
		ChatJID:    chatJID,
		SenderJID:  senderJID,
		SenderName: senderName,
		ChatName:   chatName,
		Content:    text,
		Timestamp:  evt.Info.Timestamp,
		IsFromMe:   isFromMe,
		IsGroup:    isGroup,
	}

	if err := c.db.SaveMessage(msg); err != nil {
		log.Printf("save message error: %v", err)
	}
}

func (c *Client) resolveSenderName(sender types.JID, pushName string) string {
	if !sender.IsEmpty() {
		if name := c.lookupContactName(sender); name != "" {
			return name
		}
	}
	return strings.TrimSpace(pushName)
}

func (c *Client) resolveChatDisplayName(chatJID string) string {
	if name := c.db.GetChatDisplayName(chatJID); name != "" {
		return name
	}
	if jid, err := types.ParseJID(chatJID); err == nil {
		return c.lookupContactName(jid)
	}
	return ""
}

func (c *Client) lookupContactName(jid types.JID) string {
	jid = jid.ToNonAD()

	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()

	// LID chats: resolve phone number first — saved contact full name lives on the PN entry.
	if client != nil && client.Store != nil && client.Store.LIDs != nil && jid.Server == types.HiddenUserServer {
		if pn, err := client.Store.LIDs.GetPNForLID(context.Background(), jid); err == nil && !pn.IsEmpty() {
			if name := c.contactFromStore(pn.ToNonAD()); name != "" {
				return name
			}
		}
	}

	if name := c.contactFromStore(jid); name != "" {
		return name
	}

	if jid.Server == types.DefaultUserServer {
		return "+" + jid.User
	}
	return ""
}

func (c *Client) contactFromStore(jid types.JID) string {
	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()
	if client == nil || client.Store == nil || client.Store.Contacts == nil {
		return ""
	}
	info, err := client.Store.Contacts.GetContact(context.Background(), jid)
	if err != nil || !info.Found {
		return ""
	}
	if info.FullName != "" {
		return info.FullName
	}
	if info.FirstName != "" {
		return info.FirstName
	}
	if info.BusinessName != "" {
		return info.BusinessName
	}
	if jid.Server == types.HiddenUserServer {
		return ""
	}
	if info.PushName != "" {
		return info.PushName
	}
	return ""
}

// ResolveChatLabel returns the best display name for a chat, resolving LID contacts when possible.
func (c *Client) ResolveChatLabel(chatJID string, personName, chatName, sourceQuote string, isGroup bool) string {
	if picked := store.PickDisplayName(chatJID, personName, chatName); picked != "" {
		return picked
	}
	if store.IsInvalidDisplayName(personName) && chatName != "" && !store.IsOpaqueName(chatName, chatJID) {
		return chatName
	}
	if isGroup {
		if jid, err := types.ParseJID(chatJID); err == nil {
			if name := c.getChatName(jid); name != "" && !store.IsOpaqueName(name, chatJID) {
				return name
			}
		}
		return "Group chat"
	}
	if name := c.resolveChatDisplayName(chatJID); name != "" {
		return name
	}
	if sourceQuote != "" {
		q := sourceQuote
		if len(q) > 36 {
			q = q[:36] + "…"
		}
		return "Private chat · \"" + q + "\""
	}
	return "Private chat"
}

func (c *Client) getChatName(jid types.JID) string {
	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()

	if client == nil {
		return jid.String()
	}

	info, err := client.GetGroupInfo(context.Background(), jid)
	if err != nil {
		return jid.String()
	}
	return info.Name
}

func (c *Client) SendMessage(ctx context.Context, jid types.JID, text string) error {
	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()

	if client == nil {
		return fmt.Errorf("WhatsApp client not initialized — link your account in Settings")
	}
	if !client.IsLoggedIn() {
		return fmt.Errorf("WhatsApp is not connected — wait for the green Connected status, or log out and scan the QR code again")
	}

	jid = jid.ToNonAD()
	msg := &waE2E.Message{Conversation: &text}

	_, err := client.SendMessage(ctx, jid, msg)
	if err == nil {
		return nil
	}

	// Retry with alternate JID format (LID ↔ phone number) when mapping exists.
	if jid.Server == types.HiddenUserServer && client.Store != nil && client.Store.LIDs != nil {
		if pn, pnErr := client.Store.LIDs.GetPNForLID(ctx, jid); pnErr == nil && !pn.IsEmpty() {
			if _, retryErr := client.SendMessage(ctx, pn.ToNonAD(), msg); retryErr == nil {
				return nil
			}
		}
	}
	if jid.Server == types.DefaultUserServer && client.Store != nil && client.Store.LIDs != nil {
		if lid, lidErr := client.Store.LIDs.GetLIDForPN(ctx, jid); lidErr == nil && !lid.IsEmpty() {
			if _, retryErr := client.SendMessage(ctx, lid.ToNonAD(), msg); retryErr == nil {
				return nil
			}
		}
	}

	return err
}

func (c *Client) Notify(text string) {
	if err := c.SendToSelf(c.appCtx, text); err != nil {
		log.Printf("notify error: %v", err)
	}
}

// SendToSelf messages the user's own chat and reports whether it went out.
func (c *Client) SendToSelf(ctx context.Context, text string) error {
	ownJID := c.GetOwnJID()
	if ownJID.IsEmpty() {
		return errors.New("WhatsApp is not linked")
	}
	return c.SendMessage(ctx, types.NewJID(ownJID.User, types.DefaultUserServer), text)
}

func (c *Client) SendWelcomeMessages(ctx context.Context, onStage func(stage string)) {
	ownJID := c.GetOwnJID()
	if !ownJID.IsEmpty() {
		selfJID := types.NewJID(ownJID.User, types.DefaultUserServer)
		_ = c.SendMessage(ctx, selfJID, "✅ Connected to Commit. Your dashboard is ready.")
	}

	stages := []string{"connected", "scanning", "ready"}
	for _, s := range stages {
		if onStage != nil {
			onStage(s)
		}
	}
}

func (c *Client) isSelfChat(evt *events.Message) bool {
	chat := evt.Info.Chat
	sender := evt.Info.Sender

	// Old format: chat is your phone number @s.whatsapp.net
	ownJID := c.GetOwnJID()
	if !ownJID.IsEmpty() && chat.User == ownJID.User {
		return true
	}

	// New LID format: self-chat is your LID @lid, sender LID matches chat
	if chat.Server == types.HiddenUserServer && sender.User == chat.User {
		return true
	}

	return false
}

// isOwnChat reports whether jid is the user's message-yourself chat (phone or LID form).
func (c *Client) isOwnChat(jid types.JID) bool {
	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()
	if client == nil || client.Store == nil {
		return false
	}
	switch jid.Server {
	case types.DefaultUserServer:
		return client.Store.ID != nil && jid.User == client.Store.ID.User
	case types.HiddenUserServer:
		return !client.Store.LID.IsEmpty() && jid.User == client.Store.LID.User
	}
	return false
}

func (c *Client) GetOwnJID() types.JID {
	c.mu.RLock()
	client := c.wa
	c.mu.RUnlock()

	if client == nil || client.Store.ID == nil {
		return types.JID{}
	}
	return *client.Store.ID
}

func (c *Client) startLoops(ctx context.Context) {
	c.mu.Lock()
	if c.loopsStarted {
		c.mu.Unlock()
		return
	}
	c.loopsStarted = true
	c.mu.Unlock()
	go c.backfillMissingNames(ctx)
	go c.backfillInboxCapture(ctx)
	go c.extractor.StartProcessingLoop(ctx)
	go c.reminderLoop(ctx)
}

func (c *Client) backfillMissingNames(ctx context.Context) {
	if n, err := c.db.BackfillInvalidPersonNames(); err == nil && n > 0 {
		log.Printf("backfill: fixed %d Unknown person names", n)
	}
	jids, err := c.db.GetChatJIDsNeedingNames()
	if err != nil {
		log.Printf("backfill names: %v", err)
		return
	}
	for _, chatJID := range jids {
		resolved := c.resolveChatDisplayName(chatJID)
		if resolved == "" || store.IsOpaqueName(resolved, chatJID) || store.IsInvalidDisplayName(resolved) {
			if jid, err := types.ParseJID(chatJID); err == nil {
				resolved = c.lookupContactName(jid)
			}
		}
		if resolved == "" || store.IsOpaqueName(resolved, chatJID) || store.IsInvalidDisplayName(resolved) {
			continue
		}
		person, chat := c.db.GetCommitmentNamesForChat(chatJID)
		current := store.PickDisplayName(chatJID, person, chat)
		best := store.PreferName(current, resolved)
		if best != "" && (best != current || store.IsInvalidDisplayName(person)) {
			if err := c.db.ApplyChatDisplayName(chatJID, best); err != nil {
				log.Printf("backfill name for %s: %v", chatJID, err)
			}
		}
	}
}

func (c *Client) getContainer() (*sqlstore.Container, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.container != nil {
		return c.container, nil
	}
	dbPath := filepath.Join(c.dataDir, "whatsmeow.db")
	container, err := sqlstore.New(context.Background(), "sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", dbPath), waLog.Noop)
	if err != nil {
		return nil, err
	}
	c.container = container
	return container, nil
}

func extractText(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}
	if msg.Conversation != nil {
		return *msg.Conversation
	}
	if msg.ExtendedTextMessage != nil && msg.ExtendedTextMessage.Text != nil {
		return *msg.ExtendedTextMessage.Text
	}
	return ""
}

func (c *Client) reminderLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			due, err := c.db.GetDueReminders()
			if err != nil {
				log.Printf("reminder check error: %v", err)
				continue
			}
			for _, cm := range due {
				direction := "You promised"
				if cm.Direction == "they_owe" {
					direction = cm.PersonName + " promised"
				}
				text := fmt.Sprintf("⏰ Reminder: %s — %s\n\n%s", cm.Title, direction, cm.Context)

				ownJID := c.GetOwnJID()
				if !ownJID.IsEmpty() {
					selfJID := types.NewJID(ownJID.User, types.DefaultUserServer)
					if err := c.SendMessage(ctx, selfJID, text); err != nil {
						log.Printf("send reminder error: %v", err)
						continue
					}
				}
				c.db.ClearReminder(cm.ID)
			}
		}
	}
}

// Logout disconnects and removes the session
func (c *Client) Logout() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.wa != nil {
		c.wa.Disconnect()
		c.wa = nil
	}
	c.connected = false
	if c.container != nil {
		// Windows can't delete the session file while it is open.
		if err := c.container.Close(); err != nil {
			log.Printf("logout: close session db: %v", err)
		}
		c.container = nil
	}

	if err := c.db.MarkAllUnprocessedProcessed(); err != nil {
		log.Printf("logout: clear message queue: %v", err)
	}
	if err := c.db.SetSetting("pending_fresh_scan", "true"); err != nil {
		log.Printf("logout: set fresh scan flag: %v", err)
	}

	dbPath := filepath.Join(c.dataDir, "whatsmeow.db")
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove WhatsApp session: %w", err)
		}
	}
	return nil
}

func (c *Client) onLinked() {
	if c.db.GetSetting("pending_fresh_scan") != "true" {
		return
	}
	if err := c.db.BeginFreshScan(); err != nil {
		log.Printf("link: begin fresh scan: %v", err)
	}
	_ = c.db.SetSetting("pending_fresh_scan", "")
}

func (c *Client) handleHistorySync(evt *events.HistorySync) {
	data := evt.Data
	if data == nil {
		return
	}
	conversations := data.GetConversations()
	if len(conversations) == 0 {
		return
	}

	count := 0
	for _, conv := range conversations {
		chatJID := conv.GetID()
		if chatJID == "" || chatJID == "status@broadcast" {
			continue
		}
		isGroup := strings.HasSuffix(chatJID, "@g.us")
		if !c.db.ShouldProcessChat(chatJID, isGroup) {
			continue
		}
		chatName := conv.GetDisplayName()
		if chatName == "" {
			chatName = conv.GetName()
		}

		for _, histMsg := range conv.GetMessages() {
			webMsg := histMsg.GetMessage()
			if webMsg == nil || webMsg.GetMessage() == nil {
				continue
			}
			key := webMsg.GetKey()
			if key == nil {
				continue
			}

			text := extractText(webMsg.GetMessage())
			if text == "" {
				continue
			}

			ts := webMsg.GetMessageTimestamp()
			if ts == 0 {
				continue
			}
			msgTime := time.Unix(int64(ts), 0)
			scanAfter := c.db.GetScanMessagesAfter()
			if !scanAfter.IsZero() {
				if msgTime.Before(scanAfter) {
					continue
				}
			} else if msgTime.Before(time.Now().AddDate(0, 0, -3)) {
				continue
			}

			isFromMe := key.GetFromMe()
			senderJID := key.GetParticipant()
			if senderJID == "" && !isGroup {
				if isFromMe {
					ownJID := c.GetOwnJID()
					if !ownJID.IsEmpty() {
						senderJID = ownJID.String()
					}
				} else {
					senderJID = chatJID
				}
			}
			var senderJIDParsed types.JID
			if parsed, err := types.ParseJID(senderJID); err == nil {
				senderJIDParsed = parsed
			}
			senderName := c.resolveSenderName(senderJIDParsed, webMsg.GetPushName())

			if chatName == "" && !isGroup && !isFromMe {
				chatName = senderName
			} else if chatName == "" && !isGroup && isFromMe {
				if parsed, err := types.ParseJID(chatJID); err == nil {
					chatName = c.resolveChatDisplayName(parsed.String())
				}
			}

			msg := &store.Message{
				ID:         key.GetID(),
				ChatJID:    chatJID,
				SenderJID:  senderJID,
				SenderName: senderName,
				ChatName:   chatName,
				Content:    text,
				Timestamp:  msgTime,
				IsFromMe:   isFromMe,
				IsGroup:    isGroup,
			}
			if err := c.db.SaveMessage(msg); err == nil {
				count++
			}
		}
	}
	if count > 0 {
		log.Printf("history sync: saved %d messages from %d conversations", count, len(conversations))
	}
}
