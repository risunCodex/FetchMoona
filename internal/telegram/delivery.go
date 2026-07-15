package telegram

import (
	"fmt"
	"strings"

	"fetchmoona/internal/security"
)

const (
	telegramDocumentLimit  = int64(50 * 1024 * 1024)
	telegramAlbumItemLimit = 10
)

// DeliveryKind tells a Telegram adapter whether an asset is safe for direct
// upload or must go through a one-time core-owned fallback action.
type DeliveryKind uint8

const (
	DeliveryUpload DeliveryKind = iota + 1
	DeliveryFallback
)

// DeliveryPlan contains only validated metadata. It intentionally does not
// contain a remote URL, which prevents Telegram ingress from becoming a CDN
// proxy or bypassing shared-core access controls.
type DeliveryPlan struct {
	Kind     DeliveryKind
	Filename string
	AssetID  string
	Upload   *DocumentUpload
	Fallback *FallbackAction
}

// PlanDelivery validates an asset before it crosses a Telegram delivery
// boundary. Files within Telegram's upload limit are direct uploads; larger
// assets require a core-owned opaque fallback reference.
func PlanDelivery(asset MediaAsset) (DeliveryPlan, error) {
	if asset.ID == "" {
		return DeliveryPlan{}, fmt.Errorf("telegram: media asset ID is required")
	}
	if asset.SizeBytes < 0 {
		return DeliveryPlan{}, fmt.Errorf("telegram: media asset size cannot be negative")
	}
	filename, err := security.SafeFilename(asset.Filename)
	if err != nil {
		return DeliveryPlan{}, fmt.Errorf("telegram: invalid media filename: %w", err)
	}
	if asset.SizeBytes <= telegramDocumentLimit {
		return DeliveryPlan{Kind: DeliveryUpload, Filename: filename, AssetID: asset.ID, Upload: &DocumentUpload{
			Filename: filename, ContentType: asset.ContentType, SizeBytes: asset.SizeBytes, Path: asset.UploadPath,
		}}, nil
	}
	fallback, err := BuildFallbackAction(asset)
	if err != nil {
		return DeliveryPlan{}, err
	}
	return DeliveryPlan{Kind: DeliveryFallback, Filename: filename, AssetID: asset.ID, Fallback: &fallback}, nil
}

// BuildFallbackAction constructs an opaque delivery action for an oversized
// asset. A fallback reference must be a core-owned identifier, not an HTTP(S)
// URL or another URI that could expose a raw CDN location.
// PlanDeliveries enforces Telegram's album cardinality before any item crosses
// the transport boundary. Each item is independently constrained by
// PlanDelivery, so a mixed album becomes safe uploads plus opaque fallbacks.
func PlanDeliveries(assets []MediaAsset) ([]DeliveryPlan, error) {
	if len(assets) == 0 || len(assets) > telegramAlbumItemLimit {
		return nil, fmt.Errorf("telegram: media album must contain 1 to %d items", telegramAlbumItemLimit)
	}
	plans := make([]DeliveryPlan, 0, len(assets))
	for _, asset := range assets {
		plan, err := PlanDelivery(asset)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func BuildFallbackAction(asset MediaAsset) (FallbackAction, error) {
	if asset.ID == "" || strings.TrimSpace(asset.FallbackReference) == "" {
		return FallbackAction{}, fmt.Errorf("telegram: oversized media requires an asset ID and fallback reference")
	}
	reference := strings.TrimSpace(asset.FallbackReference)
	if strings.Contains(reference, "://") || strings.HasPrefix(strings.ToLower(reference), "http:") || strings.HasPrefix(strings.ToLower(reference), "https:") {
		return FallbackAction{}, fmt.Errorf("telegram: fallback reference must be an opaque core reference")
	}
	return FallbackAction{AssetID: asset.ID, Reference: reference}, nil
}
