package extract

// ResultBuilder provides a fluent interface for building extract.Result consistently
// across all platform extractors (native and generic/ytdlp).
//
// Usage:
//
//	result := extract.NewResultBuilder(sourceURL, "twitter", "native").
//		Title("Post title").
//		Author("John Doe", "@johndoe").
//		Engagement(views, likes, comments, shares, bookmarks).
//		Media(mediaItems).
//		Build()
//
// This ensures consistent JSON response structure across all extractors.
type ResultBuilder struct {
	result *Result
}

// NewResultBuilder creates a new ResultBuilder with required fields
func NewResultBuilder(sourceURL, platform, profile string) *ResultBuilder {
	return &ResultBuilder{
		result: &Result{
			SourceURL:      sourceURL,
			Platform:       platform,
			ExtractProfile: profile,
			ContentType:    "post",
			Visibility:     "public",
		},
	}
}

func (b *ResultBuilder) ContentType(ct string) *ResultBuilder {
	b.result.ContentType = ct
	return b
}

func (b *ResultBuilder) Visibility(v string) *ResultBuilder {
	b.result.Visibility = v
	return b
}

func (b *ResultBuilder) Title(title string) *ResultBuilder {
	b.result.Title = title
	return b
}

func (b *ResultBuilder) Author(name, handle string) *ResultBuilder {
	b.result.Author = Author{Name: name, Handle: handle}
	return b
}

func (b *ResultBuilder) Engagement(views, likes, comments, shares, bookmarks int64) *ResultBuilder {
	b.result.Engagement = Engagement{
		Views:     SanitizeStat(views),
		Likes:     SanitizeStat(likes),
		Comments:  SanitizeStat(comments),
		Shares:    SanitizeStat(shares),
		Bookmarks: SanitizeStat(bookmarks),
	}
	return b
}

func (b *ResultBuilder) Media(media []MediaItem) *ResultBuilder {
	b.result.Media = media
	b.result.FileSizeBytes = SumMediaSizes(media)
	return b
}

func (b *ResultBuilder) Build() *Result {
	return b.result
}
