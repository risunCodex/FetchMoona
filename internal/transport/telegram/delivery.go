package telegram

import (
	"strings"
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
	copyLinkFailed
	copyFallbackReady
	copyCallbackInvalid
	copyLinkSuccess
	copyLinkInvalidCode
	copyLinkExpired
	copyLinkReplay
	copyLinkConflict
	copyLinkUnavailable
	copyLinkAlready
	copyUnlinkSuccess
	copyUnlinkNotLinked
	copyStatusLinked
	copyStatusUnlinked
)

func localized(locale Locale, key copyKey) string {
	indonesian := locale == LocaleIndonesian
	switch key {
	case copyStart:
		if indonesian {
			return "Halo! Kirim /help untuk melihat perintah yang tersedia."
		}
		return "Hello! Send /help to see the available commands."
	case copyHelp:
		if indonesian {
			return "Perintah: /start, /help, /status, /link <kode>, /unlink, /dl <URL>."
		}
		return "Commands: /start, /help, /status, /link <code>, /unlink, /dl <URL>."
	case copyUnknown:
		if indonesian {
			return "Perintah tidak dikenali. Kirim /help."
		}
		return "Unknown command. Send /help."
	case copyLinkUsage:
		if indonesian {
			return "Gunakan: /link <kode> untuk tautkan akun, atau /dl <URL> untuk unduh."
		}
		return "Usage: /link <code> to link account, or /dl <URL> to download."
	case copyStatusUnavailable:
		if indonesian {
			return "Status akun belum tersedia."
		}
		return "Account status is not available yet."
	case copyQuotaExceeded:
		if indonesian {
			return "Kuota Anda sudah habis."
		}
		return "Your quota has been exhausted."
	case copyLinkFailed:
		if indonesian {
			return "Tautan tidak dapat diproses saat ini."
		}
		return "The link cannot be processed right now."
	case copyFallbackReady:
		if indonesian {
			return "File memerlukan pengiriman alternatif. Tekan tombol di bawah."
		}
		return "This file needs fallback delivery. Use the button below."
	case copyCallbackInvalid:
		if indonesian {
			return "Tautan alternatif sudah tidak berlaku."
		}
		return "This fallback link is no longer valid."
	case copyLinkSuccess:
		if indonesian {
			return "Akun berhasil ditautkan! Gunakan /status untuk melihat kuota Anda."
		}
		return "Account linked successfully! Use /status to see your quota."
	case copyLinkInvalidCode:
		if indonesian {
			return "Kode tautan tidak valid. Pastikan Anda menyalinnya dengan benar."
		}
		return "Invalid link code. Make sure you copied it correctly."
	case copyLinkExpired:
		if indonesian {
			return "Kode tautan sudah kedaluwarsa. Minta kode baru dari Dasbor."
		}
		return "Link code has expired. Request a new code from the Dashboard."
	case copyLinkReplay:
		if indonesian {
			return "Kode tautan sudah pernah digunakan."
		}
		return "This link code has already been used."
	case copyLinkConflict:
		if indonesian {
			return "Akun Telegram ini sudah tertaut ke akun lain."
		}
		return "This Telegram account is already linked to another account."
	case copyLinkUnavailable:
		if indonesian {
			return "Akun tidak tersedia untuk penautan saat ini."
		}
		return "Account is currently unavailable for linking."
	case copyLinkAlready:
		if indonesian {
			return "Akun Telegram Anda sudah tertaut. Gunakan /unlink untuk melepas."
		}
		return "Your Telegram is already linked. Use /unlink to disconnect."
	case copyUnlinkSuccess:
		if indonesian {
			return "Tautan akun berhasil dilepas."
		}
		return "Account unlinked successfully."
	case copyUnlinkNotLinked:
		if indonesian {
			return "Tidak ada akun yang tertaut."
		}
		return "No account is currently linked."
	case copyStatusLinked:
		if indonesian {
			return "Akun tertaut (\u2060%s). Sisa kuota: %d. Reset: %s."
		}
		return "Linked account (\u2060%s). Quota remaining: %d. Reset: %s."
	case copyStatusUnlinked:
		if indonesian {
			return "Akun tamu. Sisa kuota: %d. Reset: %s. Tautkan dengan /link <kode>."
		}
		return "Guest account. Quota remaining: %d. Reset: %s. Link with /link <code>."
	default:
		return ""
	}
}

const (
	telegramDocumentLimit  = int64(50 * 1024 * 1024)
	telegramAlbumItemLimit = 10
)
