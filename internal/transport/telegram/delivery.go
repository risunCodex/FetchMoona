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
)

func localized(locale Locale, key copyKey) string {
	id := locale == LocaleIndonesian
	switch key {
	case copyStart:
		if id {
			return "👋 Selamat datang di DownAria Bot!\n\nKirim URL media dari YouTube, Instagram, TikTok, Facebook, Twitter/X, dan platform lainnya.\n\nGunakan /help untuk melihat semua perintah."
		}
		return "👋 Welcome to DownAria Bot!\n\nSend a media URL from YouTube, Instagram, TikTok, Facebook, Twitter/X, and more.\n\nUse /help to see every command."
	case copyHelp:
		if id {
			return "📖 Daftar Perintah:\n\n🎯 Perintah Utama:\n/start - Mulai bot\n/help - Tampilkan bantuan\n/status - Cek status akun & kuota\n/link <kode> - Hubungkan akun DownAria\n/unlink - Lepas tautan akun\n/dl <URL> - Unduh media\n\n💡 Cara Pakai:\nKirim URL langsung, atau pakai /dl <URL>.\n\nContoh:\nhttps://youtube.com/watch?v=...\nhttps://instagram.com/p/...\nhttps://tiktok.com/@user/video/...\nhttps://web.facebook.com/share/r/..."
		}
		return "📖 Available commands:\n\n🎯 Main commands:\n/start - Start the bot\n/help - Show this help\n/status - Check account & quota\n/link <code> - Link your DownAria account\n/unlink - Unlink account\n/dl <URL> - Download media\n\n💡 How to use:\nSend a URL directly, or use /dl <URL>.\n\nExamples:\nhttps://youtube.com/watch?v=...\nhttps://instagram.com/p/...\nhttps://tiktok.com/@user/video/...\nhttps://web.facebook.com/share/r/..."
	case copyUnknown:
		if id {
			return "Pesan tidak valid atau menu tidak tersedia.\n\nKirim URL media untuk langsung download, atau pilih menu di bawah."
		}
		return "That message is not a valid command.\n\nSend a media URL to download, or use the menu below."
	case copyDefaultInvalid:
		return localized(locale, copyUnknown)
	case copyLinkUsage:
		if id {
			return "🔗 Format: /link <kode>\n\nDapatkan kode dari Console DownAria → Telegram."
		}
		return "🔗 Usage: /link <code>\n\nGet a code from the DownAria Console → Telegram page."
	case copyStatusUnavailable:
		if id {
			return "❌ Status akun belum tersedia. Coba lagi sebentar."
		}
		return "❌ Account status is unavailable right now. Please try again shortly."
	case copyQuotaExceeded:
		if id {
			return "❌ Limit harian tercapai. Upgrade ke Premium untuk kuota lebih tinggi!"
		}
		return "❌ Daily limit reached. Upgrade to Premium for a higher quota!"
	case copyExtractFailed:
		if id {
			return "❌ Gagal mengekstrak media. Coba URL lain atau coba lagi nanti."
		}
		return "❌ Failed to extract media. Try another URL or try again later."
	case copyNoFormats:
		if id {
			return "❌ Tidak ada format download tersedia untuk URL ini."
		}
		return "❌ No download formats are available for this URL."
	case copyDownloadFailed:
		if id {
			return "❌ Gagal menyiapkan unduhan. Coba lagi sebentar."
		}
		return "❌ Failed to prepare the download. Please try again shortly."
	case copySendFileFailed:
		if id {
			return "❌ Gagal mengirim file lewat Telegram."
		}
		return "❌ Failed to send the file through Telegram."
	case copyFileTooLarge:
		if id {
			return "❌ File terlalu besar untuk dikirim lewat bot Telegram.\nBatas: 50 MB."
		}
		return "❌ This file is too large to send through the Telegram bot.\nLimit: 50 MB."
	case copyFallbackReady:
		if id {
			return "⚠️ Download langsung tidak tersedia. Lanjutkan di DownAria."
		}
		return "⚠️ Direct delivery is unavailable. Continue in DownAria."
	case copyCallbackInvalid:
		if id {
			return "❌ Tombol sudah tidak berlaku. Kirim URL lagi ya."
		}
		return "❌ This button is no longer valid. Please send the URL again."
	case copyCallbackExpired:
		if id {
			return "❌ Tombol kedaluwarsa. Kirim URL lagi untuk pilihan baru."
		}
		return "❌ This button expired. Send the URL again for fresh choices."
	case copyLinkSuccess:
		if id {
			return "✅ Akun Telegram-mu berhasil dihubungkan ke akun DownAria!\nGunakan /status untuk melihat kuota."
		}
		return "✅ Your Telegram account is now linked to DownAria!\nUse /status to check your quota."
	case copyLinkInvalidCode:
		if id {
			return "❌ Kode tautan tidak valid. Pastikan kamu menyalinnya dengan benar."
		}
		return "❌ Invalid link code. Make sure you copied it correctly."
	case copyLinkExpired:
		if id {
			return "❌ Kode tautan sudah kedaluwarsa. Minta kode baru dari Console."
		}
		return "❌ Link code has expired. Request a new code from the Console."
	case copyLinkReplay:
		if id {
			return "❌ Kode tautan sudah pernah digunakan."
		}
		return "❌ This link code has already been used."
	case copyLinkConflict:
		if id {
			return "❌ Akun Telegram ini sudah tertaut ke akun lain."
		}
		return "❌ This Telegram account is already linked to another account."
	case copyLinkUnavailable:
		if id {
			return "❌ Akun tidak tersedia untuk penautan saat ini."
		}
		return "❌ Account is currently unavailable for linking."
	case copyLinkAlready:
		if id {
			return "ℹ️ Akun Telegram kamu sudah tertaut. Gunakan /unlink untuk melepas."
		}
		return "ℹ️ Your Telegram is already linked. Use /unlink to disconnect."
	case copyUnlinkSuccess:
		if id {
			return "✅ Tautan akun berhasil dilepas."
		}
		return "✅ Account unlinked successfully."
	case copyUnlinkNotLinked:
		if id {
			return "ℹ️ Tidak ada akun yang tertaut."
		}
		return "ℹ️ No account is currently linked."
	case copyProcessing:
		if id {
			return "⏳ Processing..."
		}
		return "⏳ Processing..."
	case copyExtracting:
		if id {
			return "⏳ Mengekstrak..."
		}
		return "⏳ Extracting..."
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
		if id {
			return "Help"
		}
		return "Help"
	case copyMenuStatus:
		if id {
			return "Status"
		}
		return "Status"
	case copyServerBusy:
		if id {
			return "⏳ Server sedang sibuk, coba lagi sebentar."
		}
		return "⏳ Server is busy, please try again shortly."
	case copyOriginURL:
		return "Origin URL"
	case copyOpenDownaria:
		return "Open in DownAria"
	case copyDownloading:
		if id {
			return "📥 Mengirim Media.."
		}
		return "📥 Sending Media.."
	case copyDownloadComplete:
		if id {
			return "Download selesai"
		}
		return "Download complete"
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
		return fmt.Sprintf("👤 Status Akun\n\n🎖️ Plan: %s\n📊 Sisa kuota: %d\n⏰ Reset: %s", planLabel, quota.Remaining, formatReset(quota.ResetAt))
	}
	return fmt.Sprintf("👤 Account status\n\n🎖️ Plan: %s\n📊 Remaining quota: %d\n⏰ Reset: %s", planLabel, quota.Remaining, formatReset(quota.ResetAt))
}

func statusUnlinkedMessage(locale Locale, quota Quota) string {
	if locale == LocaleIndonesian {
		return fmt.Sprintf("👤 Status Akun\n\n🎖️ Plan: FREE (tamu)\n📊 Sisa kuota: %d\n⏰ Reset: %s\n\n🔗 Tautkan akun dengan /link <kode> dari Console.", quota.Remaining, formatReset(quota.ResetAt))
	}
	return fmt.Sprintf("👤 Account status\n\n🎖️ Plan: FREE (guest)\n📊 Remaining quota: %d\n⏰ Reset: %s\n\n🔗 Link your account with /link <code> from the Console.", quota.Remaining, formatReset(quota.ResetAt))
}

func formatReset(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("15:04 UTC")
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

const (
	telegramDocumentLimit  = int64(50 * 1024 * 1024)
	telegramAlbumItemLimit = 10
)
