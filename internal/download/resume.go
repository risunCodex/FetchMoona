package download

import (
	"encoding/json"
	"os"
)

// PartState persists per-chunk completion so an interrupted download can resume.
type PartState struct {
	URL       string `json:"url"`
	TotalSize int64  `json:"total_size"`
	ChunkSize int64  `json:"chunk_size"`
	Completed []bool `json:"completed"` // index-aligned with chunk plan
}

// SaveState atomically writes the part state to path.
func SaveState(path string, state *PartState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadState reads a previously saved part state from path.
func LoadState(path string) (*PartState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var state PartState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// matches reports whether a saved state is compatible with a fresh plan.
func (s *PartState) matches(url string, totalSize, chunkSize int64) bool {
	return s.URL == url && s.TotalSize == totalSize && s.ChunkSize == chunkSize
}

// remaining returns the indices of chunks still needing download.
func (s *PartState) remaining() []int {
	var out []int
	for i, done := range s.Completed {
		if !done {
			out = append(out, i)
		}
	}
	return out
}

// completedCount returns how many chunks are already done.
func (s *PartState) completedCount() int {
	n := 0
	for _, done := range s.Completed {
		if done {
			n++
		}
	}
	return n
}
