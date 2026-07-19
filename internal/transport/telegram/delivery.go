package telegram

import (
	"fmt"
	"strings"
	"time"
)

// Locale selects the two supported bot languages.
type Locale string

const (
	LocaleIndonesian Locale = "id"
	LocaleEnglish    Locale = "en"
)

func localeFor(languageCode string) Locale {
	if strings.HasPrefix(strings.ToLower(languageCode), "id") {
		return LocaleIndonesian
	}
	return LocaleEnglish
}

type copyKey uint8

const (
	copyStart copyKey = iota
	copyHelp
	copyUnknown
	copyLinkUsage
	copyStatusUnavailable
	copyQuotaExceeded
	copyExtractFailed
	copyNoFormats
	copyDownloadFailed
	copySendFileFailed
	copyFileTooLarge
	copyFallbackReady
	copyCallbackInvalid
	copyCallbackExpired
	copyLinkSuccess
	copyLinkInvalidCode
	copyLinkExpired
	copyLinkReplay
	copyLinkConflict
	copyLinkUnavailable
	copyLinkAlready
	copyUnlinkSuccess
	copyUnlinkNotLinked
	copyProcessing
	copyExtracting
	copyExtractingSource
	copyResolvingMedia
	copyChooseQuality
	copyMenuHelp
	copyMenuStatus
	copyServerBusy
	copyDefaultInvalid
	copyOriginURL
	copyOpenDownaria
	copyDownloading
	copyDownloadComplete
	copyConverting
	copyConvertFailed
	copyMenuConvert
	copyNoAudio
	copyHideQuoteEnabled
	copyHideQuoteDisabled
)

func localized(locale Locale, key copyKey) string {
	id := locale == LocaleIndonesian
	switch key {
	case copyStart:
		if id {
			return "👋 Halo! Selamat datang di DownAria Bot.\n\n🤖 Aku bisa bantu mengunduh media dari YouTube, Instagram, TikTok, Facebook, Twitter/X, dan lainnya.\n\n📤 Kirim URL langsung untuk mulai download.\n📖 Ketik /help untuk melihat semua perintah."
		}
		return "👋 Welcome to DownAria Bot!\n\n🤖 I can help download media from YouTube, Instagram, TikTok, Facebook, Twitter/X, and more.\n\n📤 Send a URL to start downloading.\n📖 Type /help to see every command."
	case copyHelp:
		if id {
			return "📖 Bantuan DownAria\n\n🎯 Perintah utama:\n/start — mulai bot\n/help — tampilkan bantuan\n/status — cek akun dan kuota\n/link <kode> — hubungkan akun DownAria\n/unlink — lepas tautan akun\n/sd <URL> — unduh kualitas rendah otomatis\n/showdesc — tampilkan/sembunyikan deskripsi hasil\n\n💡 Cara pakai:\nKirim URL media langsung untuk kualitas terbaik, atau gunakan /sd <URL> untuk kualitas rendah.\nDeskripsi hasil disembunyikan secara default; aktifkan dengan /showdesc."
		}
		return "📖 DownAria Help\n\n🎯 Main commands:\n/start — start the bot\n/help — show this help\n/status — check your account and quota\n/link <code> — link your DownAria account\n/unlink — unlink your account\n/sd <URL> — automatically download low quality\n/showdesc — show/hide result descriptions\n\n💡 How to use:\nSend a media URL directly for the best quality, or use /sd <URL> for low quality.\nResult descriptions are hidden by default; enable them with /showdesc."
	case copyUnknown:
		if id {
			return "🤔 Pesan atau perintah ini belum dikenali.\n\n📤 Kirim URL media untuk langsung download, atau pilih menu di bawah."
		}
		return "🤔 I do not recognize that message or command.\n\n📤 Send a media URL to download it, or use the menu below."
	case copyDefaultInvalid:
		return localized(locale, copyUnknown)
	case copyLinkUsage:
		if id {
			return "🔗 Hubungkan Akun\n\n1. Buka downaria.web.id → Console\n2. Masuk ke Telegram\n3. Salin kode tautan\n4. Tempel kode di sini (atau /link <kode>)\n\n📈 Setelah terhubung, kuota Telegram free menjadi 50 download per sesi."
		}
		return "🔗 Link Your Account\n\n1. Open downaria.web.id → Console\n2. Go to Telegram\n3. Copy your link code\n4. Paste the code here (or /link <code>)\n\n📈 Once linked, the free Telegram quota becomes 50 downloads per window."
	case copyStatusUnavailable:
		if id {
			return "❌ Status Belum Tersedia\n\nMaaf, status akun belum bisa diakses saat ini.\n⏰ Coba lagi beberapa saat lagi ya."
		}
		return "❌ Status Unavailable\n\nSorry, your account status cannot be reached right now.\n⏰ Please try again in a moment."
	case copyQuotaExceeded:
		if id {
			return "❌ Kuota Habis\n\nKamu sudah menggunakan seluruh kuota untuk sesi ini.\n\n📈 Dapatkan lebih banyak kuota:\n• /link — hubungkan akun DownAria\n• Premium — upgrade di downaria.web.id\n\n📊 Gunakan /status untuk melihat waktu reset."
		}
		return "❌ Quota Reached\n\nYou have used all available downloads for this window.\n\n📈 Get more quota:\n• /link — link your DownAria account\n• Premium — upgrade at downaria.web.id\n\n📊 Use /status to see the reset time."
	case copyExtractFailed:
		if id {
			return "❌ Gagal Ekstrak Media\n\nMedia dari URL tersebut tidak dapat dibaca.\n\n💡 Coba periksa URL, gunakan tautan lain, atau ulangi beberapa saat lagi."
		}
		return "❌ Could Not Extract Media\n\nThe media at that URL could not be read.\n\n💡 Check the URL, try a different link, or retry in a moment."
	case copyNoFormats:
		if id {
			return "❌ Format Tidak Tersedia\n\nTidak ada format media yang dapat diunduh dari URL ini.\n\n💡 Mungkin tautan tersebut tidak berisi media yang didukung."
		}
		return "❌ No Downloadable Format\n\nThere is no media format available to download from this URL.\n\n💡 The link may not contain supported media."
	case copyDownloadFailed:
		if id {
			return "❌ Download Gagal\n\nTerjadi kendala saat menyiapkan file untuk dikirim.\n⏰ Silakan coba lagi beberapa saat lagi."
		}
		return "❌ Download Failed\n\nSomething went wrong while preparing the file to send.\n⏰ Please try again in a moment."
	case copySendFileFailed:
		if id {
			return "❌ Gagal Mengirim File\n\nFile sudah disiapkan, tetapi Telegram tidak dapat menerimanya.\n💡 Coba kirim URL yang sama sekali lagi."
		}
		return "❌ Could Not Send File\n\nThe file was prepared, but Telegram could not accept it.\n💡 Please try the same URL again."
	case copyFileTooLarge:
		if id {
			return "❌ File Terlalu Besar\n\nFile ini melebihi batas 50 MB dari Telegram, jadi bot tidak bisa mengirimkannya.\n\n💡 Coba kualitas yang lebih rendah atau download lewat downaria.web.id."
		}
		return "❌ File Too Large\n\nThis file exceeds Telegram's 50 MB limit, so the bot cannot send it.\n\n💡 Try a lower quality or download it from downaria.web.id."
	case copyFallbackReady:
		if id {
			return "⚠️ Pengiriman Langsung Tidak Tersedia\n\nMedia tidak dapat dikirim langsung melalui Telegram.\n🔗 Lanjutkan lewat tombol Open in DownAria di bawah."
		}
		return "⚠️ Direct Delivery Is Unavailable\n\nThe media cannot be sent through Telegram directly.\n🔗 Continue with the Open in DownAria button below."
	case copyCallbackInvalid:
		if id {
			return "❌ Tombol Tidak Berlaku\n\nTombol ini sudah tidak dapat digunakan.\n📤 Kirim URL lagi untuk mendapatkan pilihan baru."
		}
		return "❌ Button Is No Longer Valid\n\nThis button can no longer be used.\n📤 Send the URL again to get fresh options."
	case copyCallbackExpired:
		if id {
			return "❌ Sesi Berakhir\n\nPilihan download ini sudah kedaluwarsa.\n📤 Kirim URL lagi untuk mendapatkan pilihan baru."
		}
		return "❌ Session Expired\n\nThese download options have expired.\n📤 Send the URL again to get fresh options."
	case copyLinkSuccess:
		if id {
			return "✅ Akun Berhasil Terhubung!\n\nAkun Telegram kamu sekarang tertaut dengan DownAria.\n\n📊 Ketik /status untuk melihat kuota kamu."
		}
		return "✅ Account Linked Successfully!\n\nYour Telegram account is now linked to DownAria.\n\n📊 Type /status to check your quota."
	case copyLinkInvalidCode:
		if id {
			return "❌ Kode Tidak Valid\n\nKode tautan tidak dikenali. Pastikan kode disalin dengan benar dari Console DownAria.\n\n💡 Buat kode baru bila diperlukan."
		}
		return "❌ Invalid Code\n\nThat link code is not recognized. Make sure it was copied correctly from the DownAria Console.\n\n💡 Generate a new code if needed."
	case copyLinkExpired:
		if id {
			return "❌ Kode Kedaluwarsa\n\nKode tautan ini sudah tidak berlaku.\n\n💡 Minta kode baru dari downaria.web.id → Console → Telegram."
		}
		return "❌ Code Expired\n\nThis link code is no longer valid.\n\n💡 Request a new one at downaria.web.id → Console → Telegram."
	case copyLinkReplay:
		if id {
			return "❌ Kode Sudah Dipakai\n\nSetiap kode tautan hanya dapat digunakan satu kali.\n\n💡 Buat kode baru dari Console DownAria."
		}
		return "❌ Code Already Used\n\nEach link code can only be used once.\n\n💡 Generate a new code from the DownAria Console."
	case copyLinkConflict:
		if id {
			return "❌ Telegram Sudah Tertaut\n\nAkun Telegram ini sudah terhubung dengan akun DownAria lain.\n\n💡 Gunakan /unlink dahulu bila ingin menggantinya."
		}
		return "❌ Telegram Already Linked\n\nThis Telegram account is already linked to a different DownAria account.\n\n💡 Use /unlink first if you want to change it."
	case copyLinkUnavailable:
		if id {
			return "❌ Akun Belum Tersedia\n\nAkun tidak dapat ditautkan saat ini.\n⏰ Coba lagi beberapa saat lagi."
		}
		return "❌ Account Unavailable\n\nThe account cannot be linked right now.\n⏰ Please try again in a moment."
	case copyLinkAlready:
		if id {
			return "ℹ️ Akun Sudah Terhubung\n\nTelegram kamu sudah tertaut dengan DownAria.\n\n📊 Cek kuota: /status\n🔗 Lepas tautan: /unlink"
		}
		return "ℹ️ Account Already Linked\n\nYour Telegram is already linked to DownAria.\n\n📊 Check quota: /status\n🔗 Unlink: /unlink"
	case copyUnlinkSuccess:
		if id {
			return "✅ Tautan Dilepas\n\nAkun Telegram tidak lagi terhubung dengan DownAria.\n\n📊 Kuota kembali ke batas guest.\n🔗 Gunakan /link jika ingin terhubung lagi."
		}
		return "✅ Account Unlinked\n\nYour Telegram account is no longer connected to DownAria.\n\n📊 Your quota has returned to the guest limit.\n🔗 Use /link when you want to connect again."
	case copyUnlinkNotLinked:
		if id {
			return "ℹ️ Belum Ada Akun Tertaut\n\nTelegram kamu belum terhubung dengan akun DownAria mana pun.\n\n🔗 Gunakan /link <kode> untuk menghubungkan akun."
		}
		return "ℹ️ No Linked Account\n\nYour Telegram is not linked to a DownAria account yet.\n\n🔗 Use /link <code> to connect your account."
	case copyProcessing:
		return "⏳ Processing..."
	case copyExtracting:
		if id {
			return "⏳ Mengekstrak media..."
		}
		return "⏳ Extracting media..."
	case copyExtractingSource:
		if id {
			return "Mengekstrak sumber..."
		}
		return "Extracting source..."
	case copyResolvingMedia:
		if id {
			return "Menyiapkan media..."
		}
		return "Preparing media..."
	case copyChooseQuality:
		if id {
			return "Pilih kualitas unduhan:"
		}
		return "Choose a download quality:"
	case copyMenuHelp:
		return "Help"
	case copyMenuStatus:
		return "Status"
	case copyServerBusy:
		if id {
			return "⏳ Server Sedang Sibuk\n\nServer sedang melayani banyak permintaan.\n⏰ Silakan coba lagi dalam beberapa saat."
		}
		return "⏳ Server Is Busy\n\nThe server is handling many requests right now.\n⏰ Please try again in a moment."
	case copyOriginURL:
		return "Origin URL"
	case copyOpenDownaria:
		return "Open in DownAria"
	case copyDownloading:
		if id {
			return "📥 Mengirim media..."
		}
		return "📥 Sending media..."
	case copyDownloadComplete:
		if id {
			return "✅ Download selesai"
		}
		return "✅ Download complete"
	case copyConverting:
		if id {
			return "🎧 Mengkonversi ke MP3..."
		}
		return "🎧 Converting to MP3..."
	case copyConvertFailed:
		if id {
			return "❌ Gagal mengkonversi ke MP3. Coba lagi nanti."
		}
		return "❌ Could not convert to MP3. Please try again."
	case copyMenuConvert:
		if id {
			return "🎧 Konversi ke MP3"
		}
		return "🎧 Convert to MP3"
	case copyNoAudio:
		if id {
			return "❌ Media ini tidak memiliki trek audio untuk dikonversi."
		}
		return "❌ This media has no audio track to convert."
	case copyHideQuoteEnabled:
		if id {
			return "✅ Deskripsi hasil disembunyikan lagi.\nKirim /showdesc untuk menampilkannya."
		}
		return "✅ Result descriptions are hidden again.\nSend /showdesc to show them."
	case copyHideQuoteDisabled:
		if id {
			return "✅ Deskripsi hasil ditampilkan.\nKirim /showdesc lagi untuk menyembunyikannya."
		}
		return "✅ Result descriptions are shown.\nSend /showdesc again to hide them."
	default:
		return ""
	}
}

func progressText(label string, step, total int) string {
	if total <= 0 {
		total = 1
	}
	if step < 0 {
		step = 0
	}
	if step > total {
		step = total
	}
	filled := int(float64(step) / float64(total) * 8)
	bar := strings.Repeat("█", filled) + strings.Repeat("░", 8-filled)
	return fmt.Sprintf("%s\n%s %d/%d", label, bar, step, total)
}

func statusLinkedMessage(locale Locale, plan string, quota Quota) string {
	planLabel := strings.ToUpper(strings.TrimSpace(plan))
	if planLabel == "" {
		planLabel = "FREE"
	}
	if locale == LocaleIndonesian {
		return fmt.Sprintf("👤 Status Akun\n\n🎖️ Plan: %s\n📊 Sisa kuota: %d\n⏰ Reset: %s\n\n🔗 Gunakan /unlink untuk melepas tautan akun.", planLabel, quota.Remaining, formatReset(quota.ResetAt))
	}
	return fmt.Sprintf("👤 Account Status\n\n🎖️ Plan: %s\n📊 Remaining quota: %d\n⏰ Reset: %s\n\n🔗 Use /unlink to disconnect your account.", planLabel, quota.Remaining, formatReset(quota.ResetAt))
}

func statusUnlinkedMessage(locale Locale, quota Quota) string {
	if locale == LocaleIndonesian {
		return fmt.Sprintf("👤 Status Akun\n\n🎖️ Plan: FREE (tamu)\n📊 Sisa kuota: %d\n⏰ Reset: %s\n\n📈 Hubungkan akun DownAria untuk mendapatkan kuota Telegram lebih banyak.\n🔗 Gunakan /link <kode> dari Console.", quota.Remaining, formatReset(quota.ResetAt))
	}
	return fmt.Sprintf("👤 Account Status\n\n🎖️ Plan: FREE (guest)\n📊 Remaining quota: %d\n⏰ Reset: %s\n\n📈 Link your DownAria account for a larger Telegram quota.\n🔗 Use /link <code> from the Console.", quota.Remaining, formatReset(quota.ResetAt))
}

func formatReset(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("15:04 UTC")
}

// quotaExceededMessage returns the friendly quota-reached reply with a
// human-readable countdown to the next reset window. The resetAt value comes
// from the failed ReserveLink call so the user always sees exactly when
// their allowance comes back.
func quotaExceededMessage(locale Locale, resetAt time.Time) string {
	id := locale == LocaleIndonesian
	countdown := formatCountdown(time.Until(resetAt))
	if countdown == "" {
		countdown = "-"
	}
	if id {
		return fmt.Sprintf(
			"❌ Kuota Habis\n\nKamu sudah menggunakan seluruh kuota untuk sesi ini.\n⏰ Kuota akan reset dalam %s.\n\n📈 Dapatkan lebih banyak kuota:\n• /link — hubungkan akun DownAria\n• Premium — upgrade di downaria.web.id\n\n📊 Gunakan /status untuk melihat detail.",
			countdown,
		)
	}
	return fmt.Sprintf(
		"❌ Quota Reached\n\nYou have used all available downloads for this window.\n⏰ Allowance quota will reset in %s.\n\n📈 Get more quota:\n• /link — link your DownAria account\n• Premium — upgrade at downaria.web.id\n\n📊 Use /status for details.",
		countdown,
	)
}

// formatCountdown renders a duration as "Xh Ym" or "Ym" or "Xs".
func formatCountdown(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	total := int(d.Round(time.Minute).Minutes())
	hours := total / 60
	minutes := total % 60
	switch {
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%dh", hours)
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

func qualityButtonLabel(quality string, sizeBytes int64) string {
	label := strings.TrimSpace(quality)
	if label == "" {
		label = "download"
	}
	if sizeBytes > 0 {
		return fmt.Sprintf("📥 %s (%s)", label, formatBytes(sizeBytes))
	}
	return fmt.Sprintf("📥 %s", label)
}

func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

func extractPreview(locale Locale, result *ResultLike) string {
	_ = locale
	if result == nil {
		return ""
	}
	title := strings.TrimSpace(result.Title)
	author := strings.TrimSpace(result.Author)
	platform := strings.TrimSpace(result.Platform)
	switch {
	case title != "" && author != "" && platform != "":
		return fmt.Sprintf("🎬 %s\n👤 %s\n🌐 %s", title, author, platform)
	case title != "" && platform != "":
		return fmt.Sprintf("🎬 %s\n🌐 %s", title, platform)
	case title != "":
		return "🎬 " + title
	case platform != "":
		return "🌐 " + platform
	default:
		return ""
	}
}

// ResultLike is a tiny projection used by preview formatting to avoid import cycles in helpers.
type ResultLike struct {
	Title    string
	Author   string
	Platform string
}

const telegramAlbumItemLimit = 10
