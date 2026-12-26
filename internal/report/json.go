package report

import "encoding/json"

// MarshalJSON formats v as indented JSON followed by a trailing newline.
func MarshalJSON(v any) (string, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
