package i18n

var idTranslations = map[string]string{
	// Common
	"error_generic": "❌ Terjadi kesalahan. Coba lagi nanti.",
	"error_banned":  "❌ Akun Anda telah diblokir dari menggunakan bot ini.",
	"limit_reached": "❌ Limit harian tercapai. Upgrade ke Premium untuk limit lebih tinggi!",
	"processing":    "⏳ Processing...",

	// Start
	"welcome":        "👋 Selamat datang di DownAria Bot!",
	"status_account": "📊 Status Akun: %s",
	"send_url":       "Kirim URL untuk download media dari:\n• YouTube\n• Instagram\n• TikTok\n• Twitter/X\n• Dan platform lainnya",
	"use_help":       "Gunakan /help untuk melihat semua perintah.",

	// Tiers
	"tier_free":          "FREE",
	"tier_premium":       "PREMIUM ⭐",
	"tier_premium_plus":  "PREMIUM PLUS ⭐⭐",
	"limit_free":         "10/hari",
	"limit_premium":      "100/hari",
	"limit_premium_plus": "500/hari",

	// Help
	"help_title":         "📖 Daftar Perintah:",
	"help_main":          "🎯 Perintah Utama:",
	"help_referral":      "🎁 Referral & Premium:",
	"help_admin":         "👑 Admin (khusus):",
	"help_usage":         "💡 Cara Pakai:",
	"help_example":       "Contoh:",
	"help_cmd_start":     "Mulai bot",
	"help_cmd_help":      "Tampilkan bantuan",
	"help_cmd_status":    "Cek status akun & limit",
	"help_cmd_refer":     "Dapatkan link referral",
	"help_cmd_redeem":    "Tukar kode referral",
	"help_cmd_stats":     "Statistik bot",
	"help_cmd_vip":       "Berikan Premium",
	"help_cmd_ban":       "Ban user",
	"help_cmd_broadcast": "Kirim pesan ke semua",

	// Status
	"status_title":  "👤 Status Akun",
	"status_tier":   "🎖️ Tier: %s",
	"status_limit":  "📊 Limit: %s",
	"status_stats":  "📈 Statistik:",
	"status_today":  "• Hari ini: %d download",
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

	// History
	"history_title": "📜 Riwayat Download (10 terakhir)",
	"history_empty": "Belum ada riwayat download.",

	// Referral
	"referral_title":   "🎁 Kode Referral Kamu",
	"referral_code":    "📋 Kode: %s",
	"referral_link":    "🔗 Link: %s",
	"referral_stats":   "📊 Statistik:",
	"referral_used":    "• Digunakan: %d kali",
	"referral_limit":   "• Limit: %d",
	"referral_rewards": "🎁 Reward:",
	"referral_reward1": "• 1 teman = 1 hari Premium",
	"referral_reward2": "• 5 teman = 1 minggu Premium",
	"referral_reward3": "• 10 teman = 1 bulan Premium",
	"referral_share":   "Bagikan link ke teman untuk mendapat Premium gratis!",
	"referral_failed":  "❌ Gagal membuat kode referral",

	// Redeem
	"redeem_format":           "❌ Format salah. Gunakan: /redeem <kode>\n\nContoh: /redeem REF12345678",
	"redeem_success":          "✅ Kode berhasil ditukar!\n\n🎉 Selamat! Akun kamu telah diupgrade.\n\nGunakan /status untuk cek tier baru kamu.",
	"redeem_failed":           "❌ %s",
	"referral_code_invalid":   "❌ Kode referral tidak valid atau sudah kadaluarsa.",
	"referral_code_exhausted": "❌ Kode ini sudah mencapai batas penggunaan.",
	"referral_already_used":   "❌ Kamu sudah pernah menggunakan kode ini.",

	// Admin
	"admin_only":        "❌ Perintah ini hanya untuk admin",
	"stats_title":       "📊 Statistik Bot",
	"stats_users":       "👥 Total Users: %d",
	"stats_premium":     "🎖️ Premium Users: %d",
	"stats_downloads":   "📥 Total Downloads: %d",
	"stats_success":     "✅ Success Rate: %.1f%%",
	"stats_today":       "📈 Hari Ini:",
	"stats_today_dl":    "• Downloads: %d",
	"stats_today_users": "• New Users: %d",
	"stats_failed":      "❌ Gagal mengambil statistik",

	"vip_format":  "❌ Format: /vip <telegram_id> <days>\n\nContoh: /vip 123456789 30",
	"vip_success": "✅ User %d telah diupgrade ke Premium untuk %d hari",
	"vip_failed":  "❌ Gagal update user",

	"ban_format":  "❌ Format: /ban <telegram_id>",
	"ban_success": "✅ User %d telah dibanned",
	"ban_failed":  "❌ Gagal ban user",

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
