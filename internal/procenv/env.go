package procenv

import "os"

func MinimalEnv() []string {
	keys := []string{"PATH", "SYSTEMROOT", "WINDIR", "HOME", "TMP", "TEMP"}
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}
