package httpapi

import (
	"fmt"
	"net/url"
	"strings"
)

// Validation rules for Part 2. Centralised so the same rules apply on
// create AND on appending media.
const (
	maxURLLength    = 2048 // RFC-recommended practical cap
	maxURLsPerArray = 20   // per the brief's suggested limit
	maxNameLength   = 256
	maxSKULength    = 64
)

// validationError carries one or more field-level problems back to the
// client as a single 400 body.
type validationError struct {
	fields []fieldIssue
}

type fieldIssue struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (v *validationError) add(field, msg string) {
	v.fields = append(v.fields, fieldIssue{Field: field, Message: msg})
}

func (v *validationError) ok() bool { return len(v.fields) == 0 }

func (v *validationError) Error() string {
	msgs := make([]string, 0, len(v.fields))
	for _, f := range v.fields {
		msgs = append(msgs, f.Field+": "+f.Message)
	}
	return strings.Join(msgs, "; ")
}

// validateName enforces non-empty + reasonable length.
func validateName(name string, ve *validationError) string {
	name = strings.TrimSpace(name)
	if name == "" {
		ve.add("name", "must be a non-empty string")
	} else if len(name) > maxNameLength {
		ve.add("name", fmt.Sprintf("must be %d characters or fewer", maxNameLength))
	}
	return name
}

func validateSKU(sku string, ve *validationError) string {
	sku = strings.TrimSpace(sku)
	if sku == "" {
		ve.add("sku", "must be a non-empty string")
	} else if len(sku) > maxSKULength {
		ve.add("sku", fmt.Sprintf("must be %d characters or fewer", maxSKULength))
	}
	return sku
}

// validateURLs checks each URL and enforces the per-array cap.
// `kind` is the field name used in error messages (e.g. "image_urls").
// Returns the trimmed/canonicalised URLs.
func validateURLs(kind string, urls []string, ve *validationError) []string {
	if len(urls) > maxURLsPerArray {
		ve.add(kind, fmt.Sprintf("must contain at most %d URLs per request", maxURLsPerArray))
		return urls
	}
	out := make([]string, 0, len(urls))
	for i, raw := range urls {
		s := strings.TrimSpace(raw)
		if s == "" {
			ve.add(fmt.Sprintf("%s[%d]", kind, i), "must be a non-empty string")
			continue
		}
		if len(s) > maxURLLength {
			ve.add(fmt.Sprintf("%s[%d]", kind, i), fmt.Sprintf("must be %d characters or fewer", maxURLLength))
			continue
		}
		u, err := url.Parse(s)
		if err != nil {
			ve.add(fmt.Sprintf("%s[%d]", kind, i), "is not a valid URL")
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			ve.add(fmt.Sprintf("%s[%d]", kind, i), "must use http:// or https:// scheme")
			continue
		}
		if u.Host == "" {
			ve.add(fmt.Sprintf("%s[%d]", kind, i), "must include a host")
			continue
		}
		out = append(out, s)
	}
	return out
}
