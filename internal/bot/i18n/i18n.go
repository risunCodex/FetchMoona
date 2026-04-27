package i18n

import (
	"fmt"

	"github.com/go-telegram/bot/models"
)

type Lang string

const (
	ID Lang = "id"
	EN Lang = "en"
)

var translations = map[Lang]map[string]string{
	ID: idTranslations,
	EN: enTranslations,
}

// DetectLang detects language from Telegram user language_code
func DetectLang(from *models.User) Lang {
	if from != nil && from.LanguageCode == "id" {
		return ID
	}
	// Default to English
	return EN
}

// T translates a key to the given language with optional formatting
func T(lang Lang, key string, args ...interface{}) string {
	if trans, ok := translations[lang]; ok {
		if msg, ok := trans[key]; ok {
			if len(args) > 0 {
				return fmt.Sprintf(msg, args...)
			}
			return msg
		}
	}
	return key
}
