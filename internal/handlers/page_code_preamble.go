package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf16"
)

const (
	maxCodePreambleBytes      = 250_000
	maxCodePreamblePartLength = 50_000
	maxCompiledJsLength       = 150_000
	maxCodeProgramBytes       = 100_000
)

var codePreambleRequiredKeys = []string{"imports", "top", "body"}

// isJSONNull reports whether raw is absent or the JSON literal null.
func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// validateCodePreamble checks a page's persisted code preamble. Empty or null
// is valid and clears the column; anything else must be an object with string
// imports, top and body, an optional numeric version and an optional string
// compiledJs and program. String limits count UTF-16 code units, matching the editor.
func validateCodePreamble(raw json.RawMessage) error {
	if isJSONNull(raw) {
		return nil
	}
	if len(raw) > maxCodePreambleBytes {
		return fmt.Errorf("codePreamble must be %d bytes or fewer", maxCodePreambleBytes)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New("codePreamble must be a JSON object")
	}
	for key, value := range fields {
		switch key {
		case "version":
			var version float64
			if isJSONNull(value) || json.Unmarshal(value, &version) != nil {
				return errors.New("codePreamble.version must be a number")
			}
		case "imports", "top", "body":
			if err := checkCodePreambleString(key, value, maxCodePreamblePartLength); err != nil {
				return err
			}
		case "compiledJs":
			if err := checkCodePreambleString(key, value, maxCompiledJsLength); err != nil {
				return err
			}
		case "program":
			// The page's pure data description (initial state, queries, expressions) that sites
			// evaluate without running page code. Opaque here beyond its shape and size.
			if isJSONNull(value) {
				continue
			}
			var program map[string]json.RawMessage
			if json.Unmarshal(value, &program) != nil || program == nil {
				return errors.New("codePreamble.program must be an object")
			}
			if len(value) > maxCodeProgramBytes {
				return fmt.Errorf("codePreamble.program must be %d bytes or fewer", maxCodeProgramBytes)
			}
		default:
			return fmt.Errorf("codePreamble has unknown key %q", key)
		}
	}
	for _, key := range codePreambleRequiredKeys {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("codePreamble.%s is required", key)
		}
	}
	return nil
}

func checkCodePreambleString(key string, value json.RawMessage, limit int) error {
	var text string
	if isJSONNull(value) || json.Unmarshal(value, &text) != nil {
		return fmt.Errorf("codePreamble.%s must be a string", key)
	}
	if len(utf16.Encode([]rune(text))) > limit {
		return fmt.Errorf("codePreamble.%s must be %d characters or fewer", key, limit)
	}
	return nil
}
