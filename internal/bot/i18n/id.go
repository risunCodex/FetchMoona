package i18n

var idTranslations = map[string]string{
	// Common
	"error_generic":    "❌ Terjadi kesalahan. Coba lagi nanti.",
	"error_banned":     "❌ Akun Anda telah diblokir dari menggunakan bot ini.",
	"maintenance_mode": "Layanan Telegram sedang dalam mode pemeliharaan.",
	"limit_reached": "❌ Limit harian tercapai. Upgrade ke Premium untuk limit lebih tinggi!",
	"server_busy":   "⏳ Server sedang sibuk, coba lagi sebentar.",
	"processing":    "⏳ Processing...",

	// Start
	"welcome":        "👋 Selamat datang di DownAria Bot!",
	"status_account": "📊 Plan Akun: %s",
	"send_url":       "Kirim URL untuk download media dari:\n• YouTube\n• Instagram\n• TikTok\n• Twitter/X\n• Dan platform lainnya",
	"use_help":       "Gunakan /help untuk melihat semua perintah.",

	// Plans
	"plan_free":     "FREE",
	"plan_premium":  "PREMIUM ⭐",
	"plan_vip":      "VIP ⭐⭐",
	"limit_free":    "10/hari",
	"limit_premium": "100/hari",
	"limit_vip":     "500/hari",

	// Help
	"help_title":         "📖 Daftar Perintah:",
	"help_main":          "🎯 Perintah Utama:",
	"help_admin":         "👑 Admin (khusus):",
	"help_usage":         "💡 Cara Pakai:",
	"help_example":       "Contoh:",
	"help_cmd_start":     "Mulai bot",
	"help_cmd_help":      "Tampilkan bantuan",
	"help_cmd_status":    "Cek status akun & limit",
	"help_cmd_link":      "Hubungkan akun DownAria-mu",
	"help_cmd_stats":     "Statistik bot",
	"help_cmd_plan":      "Atur plan user",
	"help_cmd_ban":       "Ban user",
	"help_cmd_unban":     "Unban user",
	"help_cmd_broadcast": "Kirim pesan ke semua",

	// Status
	"status_title":  "👤 Status Akun",
	"status_plan":   "🎖️ Plan: %s",
	"status_limit":  "📊 Limit: %s",
	"status_stats":  "📈 Statistik:",
	"status_total":  "• Total: %d download",
	"status_member": "• Member sejak: %s",
	"expires_at":    "⏰ Berlaku hingga: %s",

	// Download
	"extracting":        "⏳ Mengekstrak...",
	"extracting_source": "Mengekstrak sumber...",
	"resolving_media":   "Menyiapkan media...",
	"sending_hd":        "Mengirim HD...",
	"sending_quality":   "Mengirim %s...",
	"uploading_quality": "Mengunggah %s...",
	"download_failed":   "❌ Gagal: %s",
	"no_formats":        "❌ Tidak ada format download tersedia untuk URL ini.",
	"extract_preview":   "%s\n\n%s",
	"select_quality":    "%s",
	"downloading":       "📥 Menyiapkan %s...",
	"download_success":  "✅ %s (%s)",
	"send_file_failed":  "❌ Gagal mengirim file.",
	"file_too_large":    "❌ File terlalu besar untuk dikirim lewat bot Telegram.\nUkuran: %s\nBatas: %s",
	"fallback_link":     "Buka link asli sebagai alternatif:\n%s",
	"oversize_fallback": "⚠️ Download langsung tidak tersedia. Lanjutkan download di Downaria.",

	// Link
	"link_format":  "❌ Format: /link <token>\n\nDapatkan token dari konsol DownAria → Profil.",
	"link_success": "✅ Akun Telegram-mu berhasil dihubungkan ke akun DownAria!",
	"link_failed":  "❌ Token tidak valid atau sudah kedaluwarsa. Buat token baru dari konsol DownAria.",

	// Admin
	"admin_only":        "❌ Perintah ini hanya untuk admin",
	"stats_title":       "📊 Statistik Bot",
	"stats_users":       "👥 Total Users: %d",
	"stats_premium":     "🎖️ Premium/VIP Users: %d",
	"stats_downloads":   "📥 Total Downloads: %d",
	"stats_today":       "📈 Hari Ini:",
	"stats_today_users": "• New Users: %d",
	"stats_failed":      "❌ Gagal mengambil statistik",

	"plan_cmd_format":  "❌ Format: /plan <telegram_id> <free|premium|vip> [hari]\n\nContoh: /plan 123456789 premium 30",
	"plan_cmd_invalid": "❌ Plan tidak valid. Gunakan: free, premium, atau vip",
	"plan_cmd_success": "✅ Plan user %d diubah ke %s",
	"plan_cmd_failed":  "❌ Gagal update plan user",

	"ban_format":  "❌ Format: /ban <telegram_id>",
	"ban_success": "✅ User %d telah dibanned",
	"ban_failed":  "❌ Gagal ban user",

	"unban_format":  "❌ Format: /unban <telegram_id>",
	"unban_success": "✅ User %d telah di-unban",
	"unban_failed":  "❌ Gagal unban user",

	"broadcast_format": "❌ Format: /broadcast <pesan>",
	"broadcast_start":  "📢 Broadcast dimulai...",
	"broadcast_failed": "❌ Gagal query users",
	"broadcast_done":   "✅ Broadcast selesai!\n• Terkirim: %d\n• Gagal: %d",

	// Inline
	"inline_help_title":   "Cara Pakai",
	"inline_help_text":    "Ketik URL setelah @bot untuk download.\n\nContoh:\n@downaria_bot https://youtube.com/watch?v=...",
	"inline_error":        "❌ URL tidak valid",
	"inline_error_detail": "Gagal: %s",

	// Default
	"default_invalid_menu": "Pesan tidak valid atau menu tidak tersedia.\n\nKirim URL media untuk langsung download, atau pilih menu di bawah.",

	// Buttons
	"btn_download_quality": "📥 %s",
	"origin_url":           "Origin URL",
	"open_in_downaria":     "Open in DownAria",
	"menu_help_button":     "Help",
	"menu_status_button":   "Status",
	"btn_platform":         "Platform: %s",
}
