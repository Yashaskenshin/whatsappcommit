# Commit

Commit enhances your WhatsApp usage by finding commitments automatically — things you said you'd do, and things others said they'd do. It auto detects when things are done.

When something goes quiet, it surfaces it for follow-up.

## How it works

You scan a QR code to link your WhatsApp account, same as WhatsApp Web. Commit runs on your machine. Every 10 seconds it reads new messages, sends them to the OpenAI API for analysis, and logs any commitments it finds.

The dashboard shows everything grouped by person: what you owe, what they owe, how long it's been. You can reply, set reminders, mark things done, or dismiss them.

## Features

- **Dashboard** — all open commitments in one view, grouped by chat. Filter by "I owe", "They owe", or "Resolved". Search across chat commitments.
- **Auto-extraction** — OpenAI reads incoming messages every 10 seconds, identifies promises and obligations, and logs them with the original quote, person, and direction.
- **Auto-resolution** — when a commitment is fulfilled in conversation (a file shared, a task confirmed, someone says "done"), Commit marks it resolved automatically.
- **Follow-ups** — surfaces things others owe you that have gone quiet. Drafts a polite nudge message and lets you send it directly from the dashboard.
- **Reminders** — set a reminder on any commitment. When it's due, Commit sends you a WhatsApp message to your own account so it shows up in your chat list.
- **Favorites** — star important chats or commitments to pin them to a dedicated tab for quick access.
- **Reply from dashboard** — respond to any commitment's chat directly from the Commit UI without switching to WhatsApp.
- **WhatsApp bot commands** — message yourself on WhatsApp to check commitments, search, or mark things done (see commands below).
- **History sync** — when you link a new device, Commit backfills your recent WhatsApp message history so commitments appear immediately.
- **Dark and light theme** — toggle from the dashboard toolbar. Respects your preference across sessions.
- **Mobile web** — the dashboard is fully responsive. Access it from your phone's browser at the same local address.
- **Inbox** — message yourself `todo:`, `owe:`, `wait:`, `ask:`, `remind:` or `note:` to capture an item without using AI.
- **UB Cares alerts** — pulls Telegram alerts from the Railway backend, forwards them to your WhatsApp self-chat and lists them by project in their own tab.
- **Chat filters** — scan everything, direct messages only, or only the chats you pick. Pause any chat or all groups.
- **Passcode protection** — the web interface is secured with a passcode (6+ characters). Your OpenAI API key and alerts token are encrypted with AES-GCM on disk.

## System requirements

- **macOS** 12 Monterey or later (Apple Silicon or Intel)
- **Windows** 10 or later (64-bit)
- An [OpenAI API key](https://platform.openai.com/api-keys)
- WhatsApp account with multi-device support

## Install

### Mac (DMG)

Download `Commit-x.x.x.dmg` from Releases, open it, and drag Commit to Applications. Then run:

```bash
/Applications/Commit.app/Contents/MacOS/Commit
```

### Windows

Download `Commit-x.x.x-windows-amd64.zip` from Releases, extract it, and run `Commit.exe`.

### From source

Requires Go 1.26.3+ and an [OpenAI API key](https://platform.openai.com/api-keys).

```bash
git clone https://github.com/Yashaskenshin/whatsappcommit.git
cd whatsappcommit
go build -o commit .
./commit
```

## Setup

Open [http://commit:9384](http://commit:9384) in your browser (or `localhost:9384`). The setup wizard will walk you through:

1. **Set a passcode** — protects the web interface and encrypts your API key
2. **Enter your OpenAI API key** — stored locally, encrypted with AES-GCM
3. **Scan the QR code** — links Commit to your WhatsApp account

Once connected, Commit scans incoming messages every 10 seconds and populates the dashboard.

After every restart, open the dashboard and enter your passcode once. Until then the saved API key and alerts token can't be decrypted, so extraction and alerts stay paused (messages queue and are processed after you unlock).

### UB Cares alerts

In Settings → Telegram alerts, paste the backend's `ALERT_API_TOKEN` and save. **Poll now** checks one page; **Pull all pending** drains the queue. More than 10 new alerts at once arrive as one summary message instead of a burst.

An alert is acknowledged to Railway only after it was sent to WhatsApp and saved locally; otherwise it is retried on the next poll. The endpoint contract is in `context.md`.

### Environment variables (optional)

| Variable | Purpose |
|----------|---------|
| `COMMIT_OPENAI_MODEL` | OpenAI model (default `gpt-6-luna`) |
| `COMMIT_ALERTS_URL`, `COMMIT_ALERTS_TOKEN` | Alerts backend. These override Settings, and keep alerts flowing before you unlock after a restart |

## WhatsApp bot commands

Message yourself on WhatsApp to interact with Commit:

| Command | Description |
|---------|-------------|
| `commitments` | List all open commitments |
| `owe @person` | Show what you owe someone |
| `done <text>` | Mark a commitment as resolved |
| `search <query>` | Find commitments by keyword |
| `todo:` `owe:` `wait:` `ask:` `remind:` `note:` | Capture an inbox item |
| `tasks` / `today` | List inbox items / today's items |
| `help` | Show available commands |

## Architecture

```
main.go              — entry point, wires up components
server/              — HTTP server, API endpoints, auth
server/static/       — embedded web UI (single-page app)
extraction/          — OpenAI API client, commitment extraction prompt
alerts/              — Railway alerts poller
store/               — SQLite database, message and commitment storage
whatsapp/            — WhatsApp client (whatsmeow), bot command handler
landing/             — marketing landing page
```

Data is stored in `~/.commit/`:
- `commit.db` — SQLite database (messages, commitments, settings)
- WhatsApp session files

## Building releases

```bash
# Mac DMG (ad-hoc signed, for local testing)
./scripts/build-mac.sh

# Mac DMG (signed + notarized, for distribution)
DEVELOPER_ID="Developer ID Application: ..." \
NOTARY_PROFILE="commit-notary" \
./scripts/build-mac.sh

# Windows zip
./scripts/build-windows.sh

# Both platforms
./scripts/build-all.sh
```

## Privacy & data

- All data stays on your machine in `~/.commit/` — messages, commitments, settings, and WhatsApp session files
- Messages are decrypted locally by the WhatsApp multi-device protocol
- Message content (including sender names and timestamps) is sent to the OpenAI API for commitment extraction — Commit does not filter or redact messages before sending
- By default OpenAI does not train on API data; its [data controls](https://platform.openai.com/docs/guides/your-data) govern what happens on its side
- No cloud storage, no telemetry, no tracking by Commit
- Your WhatsApp linked device session persists until you unlink it from your phone (Settings → Linked Devices) — even if Commit is not running, messages will queue for the next session
- To fully remove Commit: unlink the device from WhatsApp, delete the app, and delete `~/.commit/`

## Third-party services

- **OpenAI API** — commitment extraction and nudge drafts from message content
- **Railway alerts backend** (optional) — source of UB Cares alerts

## License

Private. Not open source.
