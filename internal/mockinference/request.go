package mockinference

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const MaxBodyBytes int64 = 64 << 10

type Request struct {
	Prompt string `json:"prompt"`
}

// DecodeRequest is shared with the future gateway so size and validation agree.
func DecodeRequest(body []byte) (Request, error) {
	var request Request
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || strings.TrimSpace(request.Prompt) == "" {
		return Request{}, fmt.Errorf("a nonempty prompt is required; unknown fields are not supported")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return Request{}, fmt.Errorf("exactly one JSON object is required")
	}
	return request, nil
}

// WorkUnits measures UTF-8 bytes, not tokens or actual accelerator work.
func (r Request) WorkUnits() int { return max(1, (len(r.Prompt)+255)/256) }
