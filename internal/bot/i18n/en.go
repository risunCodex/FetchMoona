package i18n

var enTranslations = map[string]string{
	// Common
	"error_generic":    "❌ An error occurred. Please try again later.",
	"error_banned":     "❌ Your account has been blocked from using this bot.",
	"maintenance_mode": "Telegram service is temporarily in maintenance mode.",
	"limit_reached": "❌ Daily limit reached. Upgrade to Premium for higher limits!",
	"server_busy":   "⏳ Server is busy, please try again in a moment.",
	"processing":    "⏳ Processing...",

	// Start
	"welcome":        "👋 Welcome to DownAria Bot!",
	"status_account": "📊 Account Plan: %s",
	"send_url":       "Send URL to download media from:\n• YouTube\n• Instagram\n• TikTok\n• Twitter/X\n• And other platforms",
	"use_help":       "Use /help to see all commands.",

	// Plans
	"plan_free":    "FREE",
	"plan_premium": "PREMIUM ⭐",
	"plan_vip":     "VIP ⭐⭐",
	"limit_free":   "10/day",
	"limit_premium": "100/day",
	"limit_vip":    "500/day",

	// Help
	"help_title":         "📖 Command List:",
	"help_main":          "🎯 Main Commands:",
	"help_admin":         "👑 Admin (restricted):",
	"help_usage":         "💡 How to Use:",
	"help_example":       "Example:",
	"help_cmd_start":     "Start bot",
	"help_cmd_help":      "Show help",
	"help_cmd_status":    "Check account status & limit",
	"help_cmd_link":      "Link your DownAria account",
	"help_cmd_stats":     "Bot statistics",
	"help_cmd_plan":      "Set user plan",
	"help_cmd_ban":       "Ban user",
	"help_cmd_unban":     "Unban user",
	"help_cmd_broadcast": "Send message to all users",

	// Status
	"status_title":  "👤 Account Status",
	"status_plan":   "🎖️ Plan: %s",
	"status_limit":  "📊 Limit: %s",
	"status_stats":  "📈 Statistics:",
	"status_total":  "• Total: %d downloads",
	"status_member": "• Member since: %s",
	"expires_at":    "⏰ Valid until: %s",

	// Download
	"extracting":        "⏳ Extracting...",
	"extracting_source": "Extracting source...",
	"resolving_media":   "Preparing media...",
	"sending_hd":        "Sending HD...",
	"sending_quality":   "Sending %s...",
	"uploading_quality": "Uploading %s...",
	"download_failed":   "❌ Failed: %s",
	"no_formats":        "❌ No download formats available for this URL.",
	"extract_preview":   "%s\n\n%s",
	"select_quality":    "%s",
	"downloading":       "📥 Preparing %s...",
	"download_success":  "✅ %s (%s)",
	"send_file_failed":  "❌ Failed to send file.",
	"file_too_large":    "❌ File is too large to send via Telegram bot.\nSize: %s\nLimit: %s",
	"fallback_link":     "Open original link instead:\n%s",
	"oversize_fallback": "⚠️ Direct download not available. Continue download at Downaria.",

	// Link
	"link_format":  "❌ Format: /link <token>\n\nGet a token from the DownAria console → Profile.",
	"link_success": "✅ Your Telegram account has been linked to your DownAria account!",
	"link_failed":  "❌ Invalid or expired token. Generate a new one from the DownAria console.",

	// Admin
	"admin_only":        "❌ This command is for admins only",
	"stats_title":       "📊 Bot Statistics",
	"stats_users":       "👥 Total Users: %d",
	"stats_premium":     "🎖️ Premium/VIP Users: %d",
	"stats_downloads":   "📥 Total Downloads: %d",
	"stats_today":       "📈 Today:",
	"stats_today_users": "• New Users: %d",
	"stats_failed":      "❌ Failed to fetch statistics",

	"plan_cmd_format":  "❌ Format: /plan <telegram_id> <free|premium|vip> [days]\n\nExample: /plan 123456789 premium 30",
	"plan_cmd_invalid": "❌ Invalid plan. Use: free, premium, or vip",
	"plan_cmd_success": "✅ User %d plan set to %s",
	"plan_cmd_failed":  "❌ Failed to update user plan",

	"ban_format":  "❌ Format: /ban <telegram_id>",
	"ban_success": "✅ User %d has been banned",
	"ban_failed":  "❌ Failed to ban user",

	"unban_format":  "❌ Format: /unban <telegram_id>",
	"unban_success": "✅ User %d has been unbanned",
	"unban_failed":  "❌ Failed to unban user",

	"broadcast_format": "❌ Format: /broadcast <message>",
	"broadcast_start":  "📢 Broadcast started...",
	"broadcast_failed": "❌ Failed to query users",
	"broadcast_done":   "✅ Broadcast completed!\n• Sent: %d\n• Failed: %d",

	// Inline
	"inline_help_title":   "How to Use",
	"inline_help_text":    "Type URL after @bot to download.\n\nExample:\n@downaria_bot https://youtube.com/watch?v=...",
	"inline_error":        "❌ Invalid URL",
	"inline_error_detail": "Failed: %s",

	// Default
	"default_invalid_menu": "Invalid message or menu unavailable.\n\nSend a media URL to download directly, or use the menu below.",

	// Buttons
	"btn_download_quality": "📥 %s",
	"origin_url":           "Origin URL",
	"open_in_downaria":     "Open in DownAria",
	"menu_help_button":     "Help",
	"menu_status_button":   "Status",
	"btn_platform":         "Platform: %s",
}
