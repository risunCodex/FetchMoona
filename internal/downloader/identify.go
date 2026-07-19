package downloader

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// MediaIdentity is the normalized type of a media artifact. Category and MIME
// are derived from file content when possible; filename and declared extensions
// are fallbacks for containers the standard library cannot identify by magic.
type MediaIdentity struct {
	Category  Category
	MIME      string
	Extension string
}

// IdentifyMediaExtension resolves extractor metadata without trusting provider
// content-type labels. It is appropriate before an artifact exists, such as
// deciding whether a multi-item extraction is an image gallery.
func IdentifyMediaExtension(ext string) MediaIdentity {
	format, ok := DetectFromExt(ext)
	if !ok {
		return MediaIdentity{Category: Unknown}
	}
	return MediaIdentity{Category: format.Category, MIME: format.MIME, Extension: format.Ext}
}

// IdentifyMediaFile identifies a downloaded artifact before it is sent to a
// consumer. File signatures take precedence over names and extractor metadata.
// A recognized extension is used only when magic-byte detection is generic,
// which is common for ISO-base media containers such as MP4 and M4A.
func IdentifyMediaFile(path, declaredExt string) (MediaIdentity, error) {
	file, err := os.Open(path)
	if err != nil {
		return MediaIdentity{}, fmt.Errorf("identify media file: open artifact: %w", err)
	}
	defer file.Close()

	var sample [512]byte
	n, readErr := file.Read(sample[:])
	if readErr != nil && readErr != io.EOF {
		return MediaIdentity{}, fmt.Errorf("identify media file: read artifact: %w", readErr)
	}
	if n == 0 {
		return MediaIdentity{}, fmt.Errorf("identify media file: artifact is empty")
	}
	if identity, ok := identityFromMIME(http.DetectContentType(sample[:n])); ok {
		return identity, nil
	}

	for _, ext := range []string{filepath.Ext(path), declaredExt} {
		if identity := IdentifyMediaExtension(ext); identity.Category != Unknown {
			return identity, nil
		}
	}
	return MediaIdentity{Category: Unknown, MIME: "application/octet-stream"}, nil
}

func identityFromMIME(value string) (MediaIdentity, bool) {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return MediaIdentity{}, false
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	for _, format := range formats {
		if format.MIME == mediaType {
			return MediaIdentity{Category: format.Category, MIME: format.MIME, Extension: format.Ext}, true
		}
	}
	return MediaIdentity{}, false
}
