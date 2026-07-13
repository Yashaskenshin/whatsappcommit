Here’s a **focused prompt for your Railway project AI** (the one that already knows your Telegram alerts). It asks that project to **expose those alerts via a pull API** so Commit on your PC can fetch them and send them to WhatsApp.

---

## Copy this prompt to your Railway project AI

```markdown
# Task: Expose Telegram alerts as a Pull API for Commit (WhatsApp client)

## Context
This Railway project already receives/handles Telegram alerts via bots. 
Do NOT rebuild Telegram from scratch — reuse the existing alert flow, storage, 
or handlers you already have.

A separate local app called **Commit** (runs on my desktop, WhatsApp linked via 
whatsmeow) will **PULL** alerts from this Railway service every ~60 seconds, 
forward them to my WhatsApp self-chat, then ACK them so they are not sent twice.

Commit cannot receive inbound webhooks (it runs on localhost). Pull-only design.

## What to build

Add HTTP endpoints that expose **Telegram-origin alerts** (or any alerts this 
project already generates from Telegram bots) in a stable JSON format.

If alerts are currently only forwarded to Telegram and not stored, add minimal 
persistence (Postgres table or reuse existing DB) so Commit can poll pending items.

### Auth
All endpoints except health require:
  Authorization: Bearer <ALERT_API_TOKEN>
Env var: ALERT_API_TOKEN (long random secret)

### Endpoints (exact paths — do not rename)

#### 1. GET /api/alerts/pending?limit=50
Returns alerts not yet delivered to Commit.
- Only status = "pending"
- Order by created_at ASC (oldest first)
- limit default 50, max 100

Response 200:
{
  "alerts": [
    {
      "id": "<uuid>",
      "source": "telegram",
      "project": "<project or bot name>",
      "severity": "info|warning|critical",
      "title": "<short title>",
      "text": "<full alert body from telegram>",
      "created_at": "<ISO8601 UTC>",
      "metadata": {
        "telegram_chat_id": "...",
        "telegram_message_id": "...",
        "bot_name": "...",
        "original_text": "..."
      }
    }
  ],
  "count": 1
}

#### 2. POST /api/alerts/ack
Body: { "ids": ["<uuid>", ...] }
Marks alerts as delivered (status=delivered, delivered_at=now()).
Idempotent. Response: { "acked": N, "ids": [...] }

#### 3. GET /api/alerts/health
Optional, no auth: { "ok": true, "service": "telegram-alerts" }

### When Telegram alerts arrive (existing flow)
Wherever you currently handle incoming Telegram bot messages / alerts:
1. Keep existing Telegram behavior (if any)
2. ALSO insert a row into alerts storage with status=pending
3. Map fields:
   - source = "telegram"
   - project = bot name or configured project label
   - severity = infer from keywords or default "info" (configurable)
   - title = first line or first 200 chars
   - text = full message text
   - metadata = chat_id, message_id, bot, etc.

Optional severity rules (configurable):
- contains "critical|down|failed|error" → critical
- contains "warn|warning" → warning
- else → info

### Database (if not already present)
Table: alerts
- id UUID PK
- source TEXT NOT NULL DEFAULT 'telegram'
- project TEXT NOT NULL
- severity TEXT NOT NULL CHECK (info|warning|critical)
- title TEXT NOT NULL
- text TEXT DEFAULT ''
- metadata JSONB DEFAULT '{}'
- status TEXT NOT NULL DEFAULT 'pending' CHECK (pending|delivered)
- created_at TIMESTAMPTZ DEFAULT NOW()
- delivered_at TIMESTAMPTZ NULL

Index: (status, created_at) WHERE status = 'pending'

### Integration points
- Hook into EXISTING Telegram bot handler(s) — document which file/function 
  now writes to alerts table
- Do not break current Telegram alert delivery
- Add env vars to Railway: ALERT_API_TOKEN, DATABASE_URL (if needed)

### Deliverables
1. Code changes in this repo (not a separate service unless necessary)
2. Migration for alerts table if new
3. README section: "Commit pull integration"
4. curl examples for pending + ack
5. Tell me:
   - Production base URL (e.g. https://xxx.up.railway.app)
   - ALERT_API_TOKEN value to configure in Commit
   - Which Telegram bots/chats feed this API

### Non-goals
- No WhatsApp code on Railway
- No push/webhooks to Commit
- No web UI for v1
```

---

## API Commit expects (share this with Railway AI)

| Method | Path | Who calls | Purpose |
|--------|------|-----------|---------|
| `GET` | `/api/alerts/pending?limit=50` | Commit (desktop) | Fetch undelivered Telegram alerts |
| `POST` | `/api/alerts/ack` | Commit | Mark as delivered after WhatsApp send |
| `GET` | `/api/alerts/health` | You / monitoring | Health check |

**Auth:** `Authorization: Bearer <ALERT_API_TOKEN>`

**Alert object (minimum fields Commit needs):**

```json
{
  "id": "uuid",
  "source": "telegram",
  "project": "monitoring-bot",
  "severity": "warning",
  "title": "Short title",
  "text": "Full Telegram alert text",
  "created_at": "2026-07-13T07:30:00Z",
  "metadata": {}
}
```

---

## What you ask Railway AI to return when done

1. **Base URL** — `https://your-app.up.railway.app`  
2. **`ALERT_API_TOKEN`** — for Commit settings (keep private)  
3. **Which Telegram bots** feed the API  
4. **Test curls:**

```bash
# Poll (what Commit will do)
curl "https://YOUR-APP.up.railway.app/api/alerts/pending?limit=50" \
  -H "Authorization: Bearer YOUR_TOKEN"

# Ack after processing
curl -X POST "https://YOUR-APP.up.railway.app/api/alerts/ack" \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"ids":["PASTE-UUID-HERE"]}'
```

---

## Flow (one line for Railway AI)

```
Telegram bot → (existing handler) → save alert pending → 
Commit polls GET /pending → sends WhatsApp → POST /ack
```

---

When Railway has this live, switch to **Agent mode** here and say: *“Wire Commit to pull Telegram alerts from Railway”* with the base URL and token. I’ll add the poller on the Commit side.