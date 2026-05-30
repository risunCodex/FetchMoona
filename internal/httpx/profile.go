package httpx

import (
	"math/rand"

	"github.com/bogdanfinn/tls-client/profiles"
)

// Profile maps a human-readable name to a tls-client ClientProfile.
type Profile struct {
	Name    string
	Profile profiles.ClientProfile
	UA      string
	SecChUA string
}

var ChromeMacOS = Profile{
	Name:    "chrome_macos",
	Profile: profiles.Chrome_146,
	UA:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36",
	SecChUA: `"Google Chrome";v="146", "Chromium";v="146", "Not_A Brand";v="24"`,
}

var FirefoxMacOS = Profile{
	Name:    "firefox_macos",
	Profile: profiles.Firefox_147,
	UA:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:147.0) Gecko/20100101 Firefox/147.0",
	SecChUA: "",
}

var ChromeWindows = Profile{
	Name:    "chrome_windows",
	Profile: profiles.Chrome_146,
	UA:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36",
	SecChUA: `"Google Chrome";v="146", "Chromium";v="146", "Not_A Brand";v="24"`,
}

// Profiles is the list of all available browser profiles.
var Profiles = []Profile{ChromeMacOS, FirefoxMacOS, ChromeWindows}

// RandomProfile returns a randomly selected browser profile.
func RandomProfile() Profile {
	return Profiles[rand.Intn(len(Profiles))]
}
