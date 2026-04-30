package i18n

var enTranslations = map[string]string{
	// Common
	"error_generic": "❌ An error occurred. Please try again later.",
	"error_banned":  "❌ Your account has been blocked from using this bot.",
	"limit_reached": "❌ Daily limit reached. Upgrade to Premium for higher limits!",
	"processing":    "⏳ Processing...",

	// Start
	"welcome":        "👋 Welcome to DownAria Bot!",
	"status_account": "📊 Account Status: %s",
	"send_url":       "Send URL to download media from:\n• YouTube\n• Instagram\n• TikTok\n• Twitter/X\n• And other platforms",
	"use_help":       "Use /help to see all commands.",

	// Tiers
	"tier_free":          "FREE",
	"tier_premium":       "PREMIUM ⭐",
	"tier_premium_plus":  "PREMIUM PLUS ⭐⭐",
	"limit_free":         "10/day",
	"limit_premium":      "100/day",
	"limit_premium_plus": "500/day",

	// Help
	"help_title":         "📖 Command List:",
	"help_main":          "🎯 Main Commands:",
	"help_referral":      "🎁 Referral & Premium:",
	"help_admin":         "👑 Admin (restricted):",
	"help_usage":         "💡 How to Use:",
	"help_example":       "Example:",
	"help_cmd_start":     "Start bot",
	"help_cmd_help":      "Show help",
	"help_cmd_status":    "Check account status & limit",
	"help_cmd_refer":     "Get referral link",
	"help_cmd_redeem":    "Redeem referral code",
	"help_cmd_stats":     "Bot statistics",
	"help_cmd_vip":       "Grant Premium",
	"help_cmd_ban":       "Ban user",
	"help_cmd_broadcast": "Send message to all users",

	// Status
	"status_title":  "👤 Account Status",
	"status_tier":   "🎖️ Tier: %s",
	"status_limit":  "📊 Limit: %s",
	"status_stats":  "📈 Statistics:",
	"status_today":  "• Today: %d downloads",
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

	// History
	"history_title": "📜 Download History (last 10)",
	"history_empty": "No download history yet.",

	// Referral
	"referral_title":   "🎁 Your Referral Code",
	"referral_code":    "📋 Code: %s",
	"referral_link":    "🔗 Link: %s",
	"referral_stats":   "📊 Statistics:",
	"referral_used":    "• Used: %d times",
	"referral_limit":   "• Limit: %d",
	"referral_rewards": "🎁 Rewards:",
	"referral_reward1": "• 1 friend = 1 day Premium",
	"referral_reward2": "• 5 friends = 1 week Premium",
	"referral_reward3": "• 10 friends = 1 month Premium",
	"referral_share":   "Share the link with friends to get free Premium!",
	"referral_failed":  "❌ Failed to create referral code",

	// Redeem
	"redeem_format":           "❌ Wrong format. Use: /redeem <code>\n\nExample: /redeem REF12345678",
	"redeem_success":          "✅ Code redeemed successfully!\n\n🎉 Congratulations! Your account has been upgraded.\n\nUse /status to check your new tier.",
	"redeem_failed":           "❌ %s",
	"referral_code_invalid":   "❌ Invalid or expired referral code.",
	"referral_code_exhausted": "❌ This code has reached its usage limit.",
	"referral_already_used":   "❌ You have already redeemed this code.",

	// Admin
	"admin_only":        "❌ This command is for admins only",
	"stats_title":       "📊 Bot Statistics",
	"stats_users":       "👥 Total Users: %d",
	"stats_premium":     "🎖️ Premium Users: %d",
	"stats_downloads":   "📥 Total Downloads: %d",
	"stats_success":     "✅ Success Rate: %.1f%%",
	"stats_today":       "📈 Today:",
	"stats_today_dl":    "• Downloads: %d",
	"stats_today_users": "• New Users: %d",
	"stats_failed":      "❌ Failed to fetch statistics",

	"vip_format":  "❌ Format: /vip <telegram_id> <days>\n\nExample: /vip 123456789 30",
	"vip_success": "✅ User %d has been upgraded to Premium for %d days",
	"vip_failed":  "❌ Failed to update user",

	"ban_format":  "❌ Format: /ban <telegram_id>",
	"ban_success": "✅ User %d has been banned",
	"ban_failed":  "❌ Failed to ban user",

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
