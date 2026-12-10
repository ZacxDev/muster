package previewchat

// vision.go — READING AN UPLOADED IMAGE (a receipt, an invoice) WITH A VISION
// MODEL, for the page that embeds the chat (the kit's muster-chat readImage).
//
// The image goes ONCE through muster, on the same chat token, the same minted
// key and the same per-preview daily cap as a chat turn (one model call
// through the LLM proxy, Ledger and all), to MUSTER_PREVIEW_CHAT_VISION_MODEL,
// and is not stored: only what the model read comes back, and only the four
// fields below, each checked for its shape. Anything that does not parse is
// left empty, never guessed.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/llmproxy"
)

// MaxImageBytes bounds one image (decoded).
const MaxImageBytes = 4 << 20

// ImageMediaTypes are the images a model is sent.
var ImageMediaTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

// ImageFields is what the model read off a document image.
type ImageFields struct {
	Vendor   string `json:"vendor"`
	Date     string `json:"date"`
	Total    string `json:"total"`
	Currency string `json:"currency"`
}

// imagePrompt asks for the four fields, as JSON.
const imagePrompt = "This is an image of a financial document (a receipt, an invoice or a statement). " +
	"Read it and answer ONLY a JSON object, with no other text: " +
	`{"vendor": the seller's or issuer's name, "date": the document's date as YYYY-MM-DD, ` +
	`"total": the total amount due or paid as a plain number with two decimals (no currency sign or thousands separator), ` +
	`"currency": its ISO 4217 code such as USD, EUR or GBP}. Use "" for any field you cannot read.`

var (
	isoDateRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
	jsonObjRe  = regexp.MustCompile(`(?s)\{.*\}`)
)

// ReadImage sends one image to model for chat's preview and answers the
// fields it read; code is "" on success, else an error code (as Turn's) and
// msg its sentence.
func (e *Engine) ReadImage(ctx context.Context, chat Chat, model, mediaType string, data []byte) (ImageFields, string, string) {
	if !ImageMediaTypes[mediaType] || len(data) == 0 || len(data) > MaxImageBytes {
		return ImageFields{}, CodeBadRequest, "send one PNG, JPEG, WebP or GIF image of at most 4 MiB"
	}
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": 300,
		"stream":     true,
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mediaType,
				"data": base64.StdEncoding.EncodeToString(data)}},
			map[string]any{"type": "text", "text": imagePrompt},
		}}},
	})
	key, err := e.Keys.Key(ctx)
	if err != nil {
		e.logf("preview chat %s: the key: %v", chat.Preview, err)
		return ImageFields{}, CodeKey, "the chat's OpenRouter key is not available just now; try again later"
	}
	res := e.call(ctx, chat, key, model, body, func(Event) {})
	switch {
	case res.status == http.StatusUnauthorized || res.status == http.StatusForbidden:
		if _, err := e.Keys.Rotate(ctx, key); err != nil {
			e.logf("preview chat %s: rotate the key: %v", chat.Preview, err)
		}
		return ImageFields{}, CodeKey, "the chat's OpenRouter key was refused and has been replaced; try again"
	case res.status == llmproxy.LedgerRefusalStatus:
		return ImageFields{}, CodeDailyCap, res.errMsg
	case res.status != http.StatusOK:
		return ImageFields{}, CodeUpstream, res.errMsg
	}
	return parseImageFields(textOf(res.blocks)), "", ""
}

// parseImageFields is the model's answer, each field kept only in its shape.
func parseImageFields(text string) ImageFields {
	var raw map[string]any
	if m := jsonObjRe.FindString(text); m == "" || json.Unmarshal([]byte(m), &raw) != nil {
		return ImageFields{}
	}
	str := func(k string) string {
		switch v := raw[k].(type) {
		case string:
			return strings.TrimSpace(v)
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return ""
	}
	var f ImageFields
	if v := str("vendor"); len(v) <= 120 && !strings.ContainsAny(v, "\n\r<>") {
		f.Vendor = v
	}
	if v := str("date"); isoDateRe.MatchString(v) {
		f.Date = v
	}
	if v, err := strconv.ParseFloat(strings.ReplaceAll(str("total"), ",", ""), 64); err == nil && v >= 0 && v < 1e12 {
		f.Total = strconv.FormatFloat(v, 'f', 2, 64)
	}
	if v := strings.ToUpper(str("currency")); currencyRe.MatchString(v) {
		f.Currency = v
	}
	return f
}
