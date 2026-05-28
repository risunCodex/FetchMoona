package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"
	"fetchmoona/internal/extract"

	tele "gopkg.in/telebot.v4"
)

var urlRegex = regexp.MustCompile(`https?://[^\s]+`)

func DownloadHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService, workerPool *services.BotWorkerPool) tele.HandlerFunc {
	return func(c tele.Context) error {
		if c.Message() == nil || c.Text() == "" {
			return nil
		}

		url := urlRegex.FindString(c.Text())
		if url == "" {
			return DefaultHandler(c)
		}

		lang := i18n.DetectLang(c.Sender())
		user, ok := models.UserFromCtx(c)
		if !ok {
			return nil
		}
		workCtx, workCancel := context.WithTimeout(context.Background(), workTimeout)
		defer workCancel()

		if err := workerPool.Acquire(workCtx); err != nil {
			return c.Send(i18n.T(lang, "server_busy"))
		}
		poolReleased := false
		releasePool := func() {
			if !poolReleased {
				poolReleased = true
				workerPool.Release()
			}
		}
		defer releasePool()

		if services.IsTelegramServiceBlocked(workCtx, userSvc.DB()) {
			return c.Send(i18n.T(lang, "maintenance_mode"))
		}

		allowed, _, err := rateSvc.Check(workCtx, user.TelegramID, user.Plan)
		if err == nil && !allowed {
			return c.Send(i18n.T(lang, "limit_reached"))
		}

		msg, _ := c.Bot().Send(c.Chat(), i18n.T(lang, "extracting"))
		if msg != nil {
			_, _ = c.Bot().Edit(msg, progressText(i18n.T(lang, "extracting_source"), 2, 8))
		}

		var media *services.Media
		err = retryWithProgress(retryInput{
			ctx: workCtx, bot: c.Bot(), msg: msg, lang: lang,
			label: i18n.T(lang, "extracting_source"),
			cfg:   services.DefaultRetryConfig(),
			fn: func() error {
				extractCtx, cancel := context.WithTimeout(workCtx, extractTimeout)
				defer cancel()
				var extractErr error
				media, extractErr = dlSvc.Extract(extractCtx, url)
				return extractErr
			},
		})
		if err != nil {
			if msg != nil {
				_, _ = c.Bot().Edit(msg, i18n.T(lang, "download_failed", err.Error()))
			}
			return nil
		}

		if err := rateSvc.DelayForPlan(workCtx, user.Plan); err != nil {
			return err
		}

		if !dlSvc.SupportsTelegramDirect(media) {
			releasePool()
			sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: url, msg: msg})
			return nil
		}

		if len(media.Formats) == 0 && !dlSvc.SupportsAlbum(media) {
			if msg != nil {
				_, _ = c.Bot().Edit(msg, i18n.T(lang, "no_formats"))
			}
			return nil
		}
		if msg != nil {
			_, _ = c.Bot().Edit(msg, progressText(i18n.T(lang, "resolving_media"), 5, 8))
		}

		webFallbackURL := dlSvc.BuildDownAriaFallbackURL(url)
		availableQualities := dlSvc.AvailableQualities(media)
		primary, alternates := choosePrimaryAndAlternates(media.Formats, availableQualities)
		if strings.TrimSpace(primary.URL) == "" {
			primary, _ = choosePrimaryFormat(media)
		}

		if dlSvc.SupportsAlbum(media) {
			if albumExceedsKnownUploadLimit(dlSvc, media, primary.Quality) {
				releasePool()
				sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: url, msg: msg})
				return nil
			}

			var album *services.PreparedAlbum
			err = retryWithProgress(retryInput{
				ctx: workCtx, bot: c.Bot(), msg: msg, lang: lang,
				label: i18n.T(lang, "resolving_media"),
				cfg:   services.DefaultRetryConfig(),
				fn: func() error {
					albumPrepareCtx, albumPrepareCancel := context.WithTimeout(workCtx, prepareTimeout)
					defer albumPrepareCancel()
					var albumErr error
					album, albumErr = dlSvc.PrepareAlbum(albumPrepareCtx, media, primary.Quality, url)
					return albumErr
				},
			})
			if err != nil {
				if msg != nil {
					_, _ = c.Bot().Edit(msg, i18n.T(lang, "download_failed", err.Error()))
				}
				return nil
			}
			defer dlSvc.CleanupPreparedAlbum(album)
			if msg != nil {
				_, _ = c.Bot().Edit(msg, progressText(i18n.T(lang, "sending_hd"), 8, 8))
			}

			if album == nil || !dlSvc.EvaluateAlbumPolicy(album.TotalBytes, album.Items).AllowUpload {
				releasePool()
				sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: url, msg: msg})
				return nil
			}

			var finalMarkup *tele.ReplyMarkup
			releasePool()
			_ = c.Delete()
			_, sendErr := sendPreparedAlbum(c, media, album, finalMarkup)
			if msg != nil {
				_ = c.Bot().Delete(msg)
			}
			if sendErr != nil {
				return c.Send(i18n.T(lang, "send_file_failed"))
			}
			return nil
		}

		if exceedsKnownUploadLimit(dlSvc, primary) {
			releasePool()
			sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: url, msg: msg})
			return nil
		}

		var prepared *services.PreparedDownload
		err = retryWithProgress(retryInput{
			ctx: workCtx, bot: c.Bot(), msg: msg, lang: lang,
			label: i18n.T(lang, "resolving_media"),
			cfg:   services.DefaultRetryConfig(),
			fn: func() error {
				dlPrepareCtx, dlPrepareCancel := context.WithTimeout(workCtx, prepareTimeout)
				defer dlPrepareCancel()
				var dlErr error
				prepared, dlErr = dlSvc.PrepareDownload(dlPrepareCtx, media, primary, url)
				return dlErr
			},
		})
		if err != nil {
			if msg != nil {
				_, _ = c.Bot().Edit(msg, i18n.T(lang, "download_failed", err.Error()))
			}
			return nil
		}
		defer dlSvc.CleanupPreparedDownload(prepared)
		if msg != nil {
			_, _ = c.Bot().Edit(msg, progressText(i18n.T(lang, "sending_hd"), 8, 8))
		}

		if prepared == nil || !dlSvc.EvaluateSendPolicy(prepared.SizeBytes).AllowUpload {
			releasePool()
			sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: url, msg: msg})
			return nil
		}

		finalMarkup := buildResultMarkup(lang, userSvc, user.TelegramID, media, alternates, webFallbackURL, url)

		releasePool()
		_ = c.Delete()
		_, sendErr := sendPreparedMedia(c, media, prepared, finalMarkup)
		if msg != nil {
			_ = c.Bot().Delete(msg)
		}
		if sendErr != nil {
			return c.Send(i18n.T(lang, "send_file_failed"))
		}
		return nil
	}
}

func newCallbackToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("150405.000000000")
	}
	return hex.EncodeToString(b[:])
}

func progressText(label string, filled int, total int) string {
	if total <= 0 {
		total = 8
	}
	if filled < 0 {
		filled = 0
	}
	if filled > total {
		filled = total
	}
	return fmt.Sprintf("%s\n[%s%s]", label, strings.Repeat("■", filled), strings.Repeat("□", total-filled))
}

func displayQuality(format services.Format) string {
	if format.Width > 0 && format.Height > 0 {
		base := fmt.Sprintf("%dx%d", format.Width, format.Height)
		switch {
		case format.Height >= 2160:
			return base + " (4K)"
		case format.Height >= 1440:
			return base + " (2K)"
		case format.Height >= 1080:
			return base + " (FHD)"
		case format.Height >= 720:
			return base + " (HD)"
		case format.Height >= 480:
			return base + " (SD)"
		default:
			return base
		}
	}
	quality := strings.TrimSpace(format.Quality)
	if quality == "" {
		return "default"
	}
	if normalized := normalizeHumanQuality(quality); normalized != "" {
		return normalized
	}
	return quality
}

func knownFormatSize(format services.Format) int64 {
	if format.Size > 0 {
		return format.Size
	}
	if format.FileSizeBytes > 0 {
		return format.FileSizeBytes
	}
	return 0
}

func exceedsKnownUploadLimit(dlSvc *services.DownloadService, format services.Format) bool {
	if dlSvc == nil {
		return false
	}
	size := knownFormatSize(format)
	return size > 0 && !dlSvc.EvaluateSendPolicy(size).AllowUpload
}

func albumExceedsKnownUploadLimit(dlSvc *services.DownloadService, media *services.Media, quality string) bool {
	if dlSvc == nil || media == nil || len(media.Items) == 0 {
		return false
	}
	var total int64
	known := false
	for _, item := range media.Items {
		selected, ok := chooseItemFormatForQuality(item.Sources, quality)
		if !ok {
			continue
		}
		size := knownFormatSize(selected)
		if size <= 0 {
			return false
		}
		known = true
		if !dlSvc.EvaluateSendPolicy(size).AllowUpload {
			return true
		}
		total += size
	}
	return known && !dlSvc.EvaluateAlbumPolicy(total, buildEstimatedAlbumItems(total)).AllowUpload
}

func chooseItemFormatForQuality(formats []services.Format, quality string) (services.Format, bool) {
	quality = strings.TrimSpace(quality)
	if quality != "" {
		for _, format := range formats {
			if strings.EqualFold(strings.TrimSpace(format.Quality), quality) {
				return format, true
			}
		}
	}
	if len(formats) == 0 {
		return services.Format{}, false
	}
	best := formats[0]
	for _, format := range formats[1:] {
		if services.QualityScore(format.Quality) > services.QualityScore(best.Quality) {
			best = format
		}
	}
	return best, true
}

func buildEstimatedAlbumItems(total int64) []*services.PreparedDownload {
	if total <= 0 {
		return nil
	}
	return []*services.PreparedDownload{{SizeBytes: total}}
}

func choosePrimaryAndAlternates(formats []services.Format, allQualities []string) (services.Format, []services.Format) {
	if len(formats) == 0 && len(allQualities) == 0 {
		return services.Format{}, nil
	}
	ordered := append([]services.Format(nil), formats...)
	if len(ordered) == 0 {
		ordered = append(ordered, services.Format{Quality: allQualities[0]})
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return services.QualityScore(ordered[i].Quality) > services.QualityScore(ordered[j].Quality)
	})
	primary := ordered[0]
	alternates := make([]services.Format, 0, len(ordered)-1)
	seen := map[string]bool{normalizeQualityKey(primary.Quality): true}
	for _, format := range ordered[1:] {
		key := normalizeQualityKey(format.Quality)
		if seen[key] {
			continue
		}
		seen[key] = true
		alternates = append(alternates, format)
	}
	for _, quality := range allQualities {
		key := normalizeQualityKey(quality)
		if seen[key] {
			continue
		}
		seen[key] = true
		alternates = append(alternates, services.Format{Quality: quality})
	}
	return primary, alternates
}

func choosePrimaryFormat(media *services.Media) (services.Format, bool) {
	if media == nil {
		return services.Format{}, false
	}
	if len(media.Formats) > 0 {
		primary, _ := choosePrimaryAndAlternates(media.Formats, nil)
		return primary, true
	}
	best := services.Format{}
	found := false
	for _, item := range media.Items {
		candidate, ok := chooseBestItemFormat(item.Sources)
		if !ok {
			continue
		}
		if !found || services.QualityScore(candidate.Quality) > services.QualityScore(best.Quality) {
			best = candidate
			found = true
		}
	}
	return best, found
}

func chooseBestItemFormat(formats []services.Format) (services.Format, bool) {
	if len(formats) == 0 {
		return services.Format{}, false
	}
	best := formats[0]
	for _, f := range formats[1:] {
		if services.QualityScore(f.Quality) > services.QualityScore(best.Quality) {
			best = f
		}
	}
	return best, true
}



func buildResultMarkup(lang i18n.Lang, userSvc *services.UserService, telegramID int64, media *services.Media, formats []services.Format, webURL string, sourceURL string) *tele.ReplyMarkup {
	markup := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(formats)+1)

	var mediaJSON []byte
	if media != nil {
		mediaJSON, _ = json.Marshal(media)
	}

	for _, format := range formats {
		token := newCallbackToken()
		choice := services.DownloadChoice{
			URL:       sourceURL,
			Quality:   format.Quality,
			DirectURL: format.URL,
			MediaJSON: mediaJSON,
		}
		if media != nil {
			choice.Platform = strings.TrimSpace(media.Platform)
			choice.Title = strings.TrimSpace(media.Title)
		}
		if err := userSvc.SaveDownloadChoice(context.Background(), telegramID, token, choice, downloadChoiceTTL); err != nil {
			continue
		}
		size := format.Size
		if size <= 0 {
			size = format.FileSizeBytes
		}
		label := displayQuality(format)
		if size > 0 {
			label = fmt.Sprintf("%s (%s)", label, formatSize(size))
		}
		rows = append(rows, markup.Row(markup.Data(label, "download_quality", token)))
	}
	if strings.TrimSpace(sourceURL) != "" {
		rows = append(rows, markup.Row(markup.URL(i18n.T(lang, "origin_url"), sourceURL)))
	} else if strings.TrimSpace(webURL) != "" {
		rows = append(rows, markup.Row(markup.URL(i18n.T(lang, "open_in_downaria"), webURL)))
	}
	if len(rows) == 0 {
		return buildFallbackMarkup(lang, webURL, sourceURL)
	}
	markup.Inline(rows...)
	return markup
}

func buildFallbackMarkup(lang i18n.Lang, webURL string, sourceURL string) *tele.ReplyMarkup {
	markup := &tele.ReplyMarkup{}
	if strings.TrimSpace(webURL) != "" {
		markup.Inline(markup.Row(markup.URL(i18n.T(lang, "open_in_downaria"), webURL)))
		return markup
	}
	markup.Inline(markup.Row(markup.URL(i18n.T(lang, "origin_url"), sourceURL)))
	return markup
}

func buildOriginOnlyMarkup(lang i18n.Lang, sourceURL string) *tele.ReplyMarkup {
	markup := &tele.ReplyMarkup{}
	markup.Inline(markup.Row(markup.URL(i18n.T(lang, "origin_url"), sourceURL)))
	return markup
}

func buildOversizeMarkup(lang i18n.Lang, webURL string, sourceURL string) *tele.ReplyMarkup {
	markup := &tele.ReplyMarkup{}
	if strings.TrimSpace(webURL) != "" {
		markup.Inline(markup.Row(markup.URL(i18n.T(lang, "open_in_downaria"), webURL)))
		return markup
	}
	return buildOriginOnlyMarkup(lang, sourceURL)
}

func sendOversizeFallbackCard(c tele.Context, lang i18n.Lang, media *services.Media, markup *tele.ReplyMarkup) error {
	thumbnail := ""
	if media != nil {
		thumbnail = strings.TrimSpace(media.ThumbnailURL)
		if thumbnail == "" {
			for _, item := range media.Items {
				if strings.TrimSpace(item.ThumbnailURL) != "" {
					thumbnail = strings.TrimSpace(item.ThumbnailURL)
					break
				}
			}
		}
	}

	caption := buildOversizeCaption(lang, media)
	if thumbnail != "" {
		_, err := c.Bot().Send(c.Chat(), &tele.Photo{File: tele.FromURL(thumbnail), Caption: caption}, &tele.SendOptions{ParseMode: tele.ModeHTML}, markup)
		if err == nil {
			return nil
		}
	}
	_, err := c.Bot().Send(c.Chat(), caption, &tele.SendOptions{ParseMode: tele.ModeHTML}, markup)
	return err
}

func buildOversizeCaption(lang i18n.Lang, media *services.Media) string {
	title := "Media"
	author := ""
	if media != nil {
		if strings.TrimSpace(media.Title) != "" {
			title = strings.TrimSpace(media.Title)
		}
		author = extract.FirstNonEmpty(string(media.Username), string(media.Author), string(media.Uploader), string(media.Channel))
	}
	title = htmlEscape(title)
	warning := i18n.T(lang, "oversize_fallback")
	if strings.TrimSpace(author) == "" {
		return fmt.Sprintf("<blockquote>%s</blockquote>\n%s", title, warning)
	}
	if !strings.HasPrefix(author, "@") {
		author = "@" + author
	}
	return fmt.Sprintf("%s\n<blockquote>%s</blockquote>\n%s", htmlEscape(author), title, warning)
}

func normalizeQualityKey(quality string) string {
	quality = strings.ToLower(strings.TrimSpace(quality))
	if quality == "" {
		return "default"
	}
	return quality
}

func normalizeHumanQuality(quality string) string {
	q := strings.ToLower(strings.TrimSpace(quality))
	switch {
	case strings.Contains(q, "2160") || strings.Contains(q, "4k"):
		return "4K"
	case strings.Contains(q, "1440") || strings.Contains(q, "2k"):
		return "2K"
	case strings.Contains(q, "1080") || strings.Contains(q, "fhd"):
		return "FHD"
	case strings.Contains(q, "720") || strings.Contains(q, "hd"):
		return "HD"
	case strings.Contains(q, "480") || strings.Contains(q, "sd"):
		return "SD"
	case strings.Contains(q, "360"):
		return "360p"
	case strings.Contains(q, "240"):
		return "240p"
	case strings.Contains(q, "144"):
		return "144p"
	case strings.Contains(q, "audio") || strings.Contains(q, "mp3"):
		return "Audio"
	default:
		return ""
	}
}
