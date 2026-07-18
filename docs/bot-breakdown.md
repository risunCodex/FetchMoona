# Bot Telegram DownAria — Breakdown

## Daftar Isi

1. [Command & Menu Tree](#1-command--menu-tree)
2. [Flow Download (Main Path)](#2-flow-download-main-path)
3. [Flow Callback Kualitas](#3-flow-callback-kualitas)
4. [Flow Link/Unlink Akun](#4-flow-linkunlink-akun)
5. [Bot Replies (All Strings)](#5-bot-replies-all-strings)
6. [Quota Matrix](#6-quota-matrix)
7. [Inline Keyboard Layout](#7-inline-keyboard-layout)
8. [File Structure & Dependencies](#8-file-structure--dependencies)

---

## 1. Command & Menu Tree

```
User Message
│
├─ /start ──────────────────────────────────►  👋 Selamat Datang / Welcome
│
├─ /help ───────────────────────────────────►  📖 Daftar Perintah / Commands
│
├─ /status ─────────────────────────────────►  👤 Status Akun (linked/unlinked)
│
├─ /link <kode> ────────────────────────────►  🔗 Link akun dari Console
│
├─ /unlink ─────────────────────────────────►  ✅ Lepas tautan akun
│
├─ /sd <URL> ───────────────────────────────►  📥 Download kualitas rendah otomatis
│
├─ URL langsung (detected by regex) ────────►  📥 Download langsung
│
└─ Lainnya / unknown ───────────────────────►  Menu default (4 tombol)
                                              ├─ [Help]       → callback: menu_help
                                              ├─ [Status]     → callback: menu_status
                                              ├─ [Bahasa Indonesia] → cb: menu_language_id
                                              └─ [English]         → cb: menu_language_en
```

### Command Registration (setMyCommands)

Bot register command menu via `SyncCommandMenu()` di setiap startup:

**ID:**
```
/start   - Mulai bot
/help    - Tampilkan bantuan
/status  - Cek akun dan kuota
/link    - Hubungkan akun DownAria
/unlink  - Lepas akun DownAria
/sd      - Unduh kualitas rendah otomatis
```

**EN:**
```
/start   - Start the bot
/help    - Show help
/status  - Check account and quota
/link    - Link a DownAria account
/unlink  - Unlink the DownAria account
/sd      - Automatically download low quality
```

### Callback Tree

```
Callback Data (from inline keyboard)
│
├─ menu_help ────────────────►  📖 Help text (SendMessage)
├─ menu_status ──────────────►  👤 Status text (SendMessage)
├─ menu_language_id ─────────►  Set locale → ID → SetChatCommands ID
├─ menu_language_en ─────────►  Set locale → EN → SetChatCommands EN
│
├─ fallback:<token> ─────────►  Consume callback → Send fallback URL
│                               (Open in DownAria)
│
└─ quality:<token> ──────────►  Consume callback → Extract → Download
                                (Choose quality from callback)
```

---

## 2. Flow Download (Main Path)

```
User sends URL (best quality) or /sd <URL> (low quality)
│
├─ 1. SendMessage: "⏳ Mengekstrak..."
│    EditMessage: "Mengekstrak sumber...\n██░░░░░░ 2/8"
│
├─ 2. ReserveLink(ctx, actor)
│    ├─ UpsertTelegramIdentity → check linked?
│    ├─ If linked ──────────► ConsumeTelegram → consumeTx(ChannelTelegram)
│    │                        Limit: FreeTelegramQuota(50) / Premium(1000) / Max(5000)
│    └─ If unlinked/guest ──► reserveGuest → Redis INCR (30/6h TTL)
│         If quota exceeded → "❌ Limit harian tercapai"
│
├─ 3. Extract(URL)
│    └─ If fail → "❌ Gagal mengekstrak media"
│
├─ 4. EditMessage: "Menyiapkan media...\n█████░░░ 5/8"
│
├─ 5. automaticQualityCandidates(media)
│    ├─ Sort by: Height desc > Width desc > FileSize desc > Quality string
│    ├─ Pick best quality (highest resolution)
│    └─ If exists SD quality (≤576p or "sd"/"480"/"360") → pick as second candidate
│       Return: [best, best_sd]  or  [best] if no SD variant
│
├─ 6. Loop candidates:
│    ├─ If file > 50MB → skip
│    └─ downloadItem(ctx, actor, principal, result, item, statusID)
│
├─ 7. downloadItem():
│    ├─ EditMessage: "📥 Mengirim Media.."
│    ├─ DownloadAndWait(URL) → download file
│    │   └─ If fail → "❌ Gagal menyiapkan unduhan"
│    ├─ Check file size > 50MB → return tooLarge=true
│    ├─ EditMessage: "📥 Mengirim Media.."
│    ├─ SendChatAction("upload_document")
│    ├─ Build buttons:
│    │   [𝗛𝗗] / [𝗦𝗗] = URL button ke alternative quality
│    │   [Origin URL]  = URL button ke source URL
│    │   (side by side, 1 row, max 2 buttons)
│    ├─ SendMedia(document/video + caption + inline_keyboard)
│    │   Caption: "<b>Author</b>\nTitle"
│    └─ DeleteMessage(statusID)
│
├─ 8. If delivered → DeleteMessage(actor.MessageID)  → hapus pesan URL user
│
└─ If all skipped (too large) → "❌ File terlalu besar"
```

---

## 3. Flow Callback Kualitas

```
User clicks callback button (quality:<token>)
│
├─ 1. AnswerCallback: "⏳ Processing..."
├─ 2. SendMessageID: "📥 Mengirim Media.."
│    └─ EditMessage: "📥 <Quality>.."  (e.g. "📥 1080p..")
│
├─ 3. Status(ctx) → check account/quota
│    └─ If fail → "❌ Gagal menyiapkan unduhan"
│
├─ 4. Extract(URL with selected quality)
│    └─ If fail → "❌ Gagal mengekstrak media"
│
├─ 5. Find matching quality in result.Media
│
├─ 6. downloadItem(ctx, actor, principal, result, item, statusID)
│
└─ (same as downloadItem above)
```

---

## 4. Flow Link/Unlink Akun

### Link (/link <kode>)

```
/link ABC123
│
├─ 1. LinkIdentity(ctx, actor, "ABC123")
│    └─ ConsumeTelegramLinkCode → verify code in DB
│        ├─ Invalid code    → "❌ Kode tautan tidak valid"
│        ├─ Expired code    → "❌ Kode sudah kedaluwarsa"
│        ├─ Already used    → "❌ Kode sudah pernah digunakan"
│        ├─ Already linked  → "ℹ️ Akun Telegram sudah tertaut"
│        └─ Success         → ✅ Akun berhasil dihubungkan
│
└─ 2. SetChatCommands(ID locale) → update per-chat command menu language
```

### Unlink (/unlink)

```
/unlink
│
├─ 1. UnlinkIdentity(ctx, actor)
│    ├─ Already unlinked → "ℹ️ Tidak ada akun yang tertaut"
│    └─ Success → "✅ Tautan akun berhasil dilepas"
│
└─ 2. Quota falls back to Redis guest quota (30/6h)
```

---

## 5. Bot Replies (All Strings)

### Startup & Navigation

```
/start

👋 Halo! Selamat datang di DownAria Bot

🤖 Saya bisa bantu kamu mengunduh media dari:
YouTube • Instagram • TikTok • Facebook • Twitter/X • dan lainnya!

📤 Cara pakai:
Kirim URL langsung, atau gunakan perintah di bawah.

📖 Bantuan: /help
```

```
/help

📖 Daftar Perintah:

🎯 Perintah Utama:
/start              Mulai bot
/help               Tampilkan bantuan
/status             Cek status akun & kuota
/link <kode>        Hubungkan akun DownAria
/unlink             Lepas tautan akun
/sd <URL>           Unduh kualitas rendah otomatis

💡 Cara Pakai:
Kirim URL langsung untuk kualitas terbaik, atau pakai /sd <URL> untuk kualitas rendah.

Contoh:
https://youtube.com/watch?v=...
https://instagram.com/p/...
https://tiktok.com/@user/video/...
```

### Status

**Linked (free/premium):**
```
👤 Status Akun

🎖️ Plan: FREE
📊 Sisa kuota: 42 dari 50
⏰ Reset: 14:30 UTC

🔗 Lepas: /unlink
```

**Unlinked (guest):**
```
👤 Status Akun

🎖️ Plan: FREE (tamu)
📊 Sisa kuota: 27 dari 30
⏰ Reset: 14:30 UTC

🔗 /link <kode> — hubungkan akun
📈 Dapatkan 50 kuota dengan link akun!
```

### Link / Unlink

```
/link <kode>

🔗 Hubungkan Akun

Untuk menautkan akun Telegram dengan
akun DownAria:

1. Buka downaria.web.id → Console
2. Masuk ke Settings → Telegram
3. Dapatkan kode tautan
4. Kirim: /link <kode>

📊 Manfaat: Kuota naik jadi 50 per sesi!
```

```
✅ Berhasil Tertaut!

Akun Telegram kamu sekarang terhubung
dengan akun DownAria!

📊 Cek kuota: /status
🔓 Kuota: 50 download per sesi
```

```
❌ Kode Tidak Valid

Kode tautan yang kamu masukkan tidak dikenal.
Pastikan kamu menyalin kode dengan benar
dari halaman Console DownAria.

💡 Coba lagi dengan kode yang baru.
```

```
❌ Kode Kedaluwarsa

Kode tautan ini sudah tidak berlaku lagi.

💡 Minta kode baru dari:
Console DownAria → Settings → Telegram
```

```
❌ Kode Sudah Dipakai

Kode tautan ini sudah pernah digunakan
sebelumnya. Setiap kode hanya bisa dipakai
satu kali.

💡 Minta kode baru dari Console.
```

```
❌ Akun Tertaut

Akun Telegram ini sudah terhubung ke
akun DownAria lain.

💡 /unlink dulu, lalu /link dengan kode baru.
```

```
❌ Tidak Tersedia

Maaf, akun tidak bisa ditautkan saat ini.
Silakan coba lagi nanti.
```

```
ℹ️ Sudah Tertaut

Akun Telegram kamu sudah terhubung
dengan akun DownAria.

🔓 Status: /status
🔗 Lepas: /unlink
```

```
/unlink

✅ Tautan Dilepas

Akun Telegram sudah tidak terhubung
dengan akun DownAria.

📊 Kuota kembali ke batas guest (30/sesi).
🔗 /link jika ingin menautkan lagi.
```

```
ℹ️ Belum Tertaut

Akun Telegram kamu belum terhubung
dengan akun DownAria mana pun.

🔗 /link <kode> — hubungkan sekarang
```

### Download Errors

```
❌ Kuota Habis

Kamu sudah menggunakan semua kuota
untuk sesi ini.
Kuota akan reset dalam 3 jam 45 menit.

📈 Dapatkan lebih banyak kuota:
• /link   — hubungkan akun (50 kuota)
• Premium — upgrade di downaria.web.id
```

```
❌ Gagal Ekstrak

Tidak bisa mengekstrak media dari URL tersebut.

💡 Coba:
• Periksa kembali URL
• Coba tautan yang berbeda
• Coba lagi nanti
```

```
❌ Format Tidak Tersedia

Maaf, tidak ada format yang bisa diunduh
dari URL tersebut.

💡 Mungkin URL ini tidak berisi media
yang didukung oleh bot.
```

```
❌ Download Gagal

Maaf, terjadi kesalahan saat menyiapkan
unduhan.

⏰ Silakan coba lagi dalam beberapa saat.
```

```
❌ Gagal Kirim

File tidak bisa dikirim melalui Telegram.
Silakan coba ulang dengan URL yang sama.
```

```
❌ File Terlalu Besar

File ini melebihi batas 50 MB dari Telegram.
Bot tidak bisa mengirim file sebesar ini.

💡 Alternatif:
• Gunakan kualitas yang lebih rendah
• Download langsung dari website DownAria
```

### Callback / Tombol

```
❌ Tombol Kedaluwarsa

Tombol ini sudah tidak berlaku lagi.
Silakan kirim ulang URL untuk mendapatkan
pilihan baru.
```

```
❌ Sesi Berakhir

Sesi download ini sudah berakhir.
Kirim URL lagi untuk mendapatkan pilihan baru.
```

```
⚠️ Download Langsung Tidak Tersedia

Tidak bisa mengirim media langsung lewat Telegram.
Silakan lanjutkan melalui website:

🔗 Klik tombol "Open in DownAria" di bawah
```

### Processing / Progress

```
⏳ Server Sibuk

Server sedang melayani banyak permintaan.

⏰ Silakan coba lagi dalam beberapa saat.
```

```
⏳ Processing...
```

```
⏳ Mengekstrak...
```

```
Mengekstrak sumber...
██░░░░░░ 2/8
```

```
Menyiapkan media...
█████░░░ 5/8
```

```
📥 Mengirim Media..
```

### Quality Selection

```
Pilih kualitas unduhan:

[📥 1080p (45 MB)]  [📥 720p (25 MB)]
[📥 480p (12 MB)]   [📥 Audio (5 MB)]
```

### Menu Button Labels

| Tombol | Callback Data | ID | EN |
|--------|--------------|----|----|
| Help | `menu_help` | Help | Help |
| Status | `menu_status` | Status | Status |
| Bahasa Indonesia | `menu_language_id` | Bahasa Indonesia | Indonesian |
| English | `menu_language_en` | English | English |

### Unknown Message (Fallback Menu)

```
Pesan tidak valid atau perintah tidak dikenal.

Kirim URL media untuk langsung download,
atau pilih menu di bawah:

[ Help ]  [ Status ]
[🇮🇩 ID ]  [ 🇬🇧 EN ]
```

---

## 6. Quota Matrix

| User | Channel | Limit | Window | Storage |
|------|---------|-------|--------|---------|
| Guest (anon web) | Web | 12 | 6h rolling | `guest_usage` (PK: channel + identity_hash) |
| Guest Telegram (unlinked) | Telegram | 30 | 6h rolling | Redis key `fetchmoona:telegram:guest-quota:<id>` (TTL 6h) |
| Free (login) | Web | 30 | 6h rolling | `user_usage.web_used` |
| Free + linked Telegram | Telegram | **50** | 6h rolling | `user_usage.telegram_used` |
| Premium (all channels) | any | 1000 | 6h rolling | `user_usage.*` |
| Max (all channels) | any | 5000 | 6h rolling | `user_usage.*` |

### ReserveLink Decision Tree

```
ReserveLink(ctx, actor)
│
├─ UpsertTelegramIdentity
│   ├─ identity.UserID == "" OR Unlinked
│   │   └─ reserveGuest → Redis INCR (30 limit, 6h TTL)
│   │
│   └─ identity.UserID != "" AND linked
│       └─ GetUser(userID)
│           └─ ConsumeTelegram → consumeTx(ChannelTelegram)
│               └─ ChannelLimit(plan, ChannelTelegram)
│                   ├─ Free    → FreeTelegramQuota (50)
│                   ├─ Premium → PremiumQuota (1000)
│                   └─ Max     → MaxQuota (5000)
```

---

## 7. Inline Keyboard Layout

### Default Menu (fallback pesan tidak dikenal)

```
┌─────────────────┐ ┌─────────────────┐
│     Help        │ │     Status      │
├─────────────────┤ ├─────────────────┤
│ Bahasa Indonesia│ │     English      │
└─────────────────┘ └─────────────────┘
```

> Rendered as `SendMenuButtons` with `[]CallbackButton` — 2 buttons per row, 2 rows total.

### Media (setelah download dokumen/video)

```
Caption: "<b>Author</b>\nTitle"
[Media file]

┌─────────┐ ┌──────────────┐
│  𝗛𝗗/𝗦𝗗  │ │  Origin URL  │
└─────────┘ └──────────────┘
```

> Rendered as `SendMedia` with `[]URLButton` — max 2 buttons in 1 row.
> - Button 1: Alternative quality URL (SD if current is HD, vice versa)
> - Button 2: Source URL
>
> Jika tidak ada alternative quality → "SD" button tetap muncul tapi URL fallback ke source URL.

---

## 8. File Structure & Dependencies

```
internal/transport/telegram/
│
├── telegram.go       — Client, TelegramAPI, Runtime, webhook handler
├── commands.go       — CommandDispatcher, dispatch logic, download flow
├── state.go          — Actor, Account, Quota, Messenger interface,
│                       AccountQuotaAdapter, RedisGuestQuotaStore
└── delivery.go       — Localization strings, status formatters, helpers

internal/server/server.go
│
└── newTelegram()     — Dependency injection, creates Runtime
    └── SyncCommandMenu()  ← called on every start
```

### Key Interfaces

```
Messenger                          (state.go:111)
  SendMessage, SendMessageID, EditMessage, DeleteMessage
  SendChatAction, SendDocument, SendMedia
  SendFallbackButton, SendMenuButtons, SendQualityButtons
  AnswerCallback

TelegramAPI                        (telegram.go:109)
  Messenger + SetWebhook + DeleteWebhook + SetCommands + GetUpdates

AccountQuota                       (state.go:68)
  ResolveLocale, SetLocale, ReserveLink, Status
  LinkIdentity, UnlinkIdentity

GuestQuotaStore                    (state.go:127)
  Reserve, Status
```

### Lifecycle

```
Server.Start()
│
├─ newTelegram()
│   ├─ GuestQuotaStore (Redis/Dev)
│   ├─ CallbackStore (Redis/Dev)
│   ├─ AccountQuotaAdapter(store, guests)
│   ├─ NewRuntime(config, deps)
│   ├─ Runtime.SyncCommandMenu()   → setMyCommands ID + EN
│   └─ return runtime
│
├─ runtime.Handler()               → webhook HTTP handler
│
└─ (production: webhook only, no Run)
    (development: Run() → polling loop)
```
