package handlers

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateCodePreamble(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	for _, raw := range []string{
		``,
		`null`,
		` null `,
		`{"imports":"","top":"","body":""}`,
		`{"version":1,"imports":"import { useState } from \"react\";","top":"","body":"const [n] = useState(0);","compiledJs":"return function useCompiledPageBindings() { return {}; };"}`,
		`{"imports":"` + long(50_000) + `","top":"","body":"","compiledJs":"` + long(150_000) + `"}`,
		`{"imports":"` + strings.Repeat("é", 50_000) + `","top":"","body":""}`,
		`{"imports":"","top":"","body":"","program":{"version":1,"queries":[]}}`,
		`{"imports":"","top":"","body":"","program":null}`,
	} {
		if err := validateCodePreamble(json.RawMessage(raw)); err != nil {
			t.Errorf("validateCodePreamble(%.60q) = %v, want nil", raw, err)
		}
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"array", `[]`, "must be a JSON object"},
		{"string", `"code"`, "must be a JSON object"},
		{"number", `1`, "must be a JSON object"},
		{"unknown key", `{"imports":"","top":"","body":"","script":"x"}`, `unknown key "script"`},
		{"missing body", `{"imports":"","top":""}`, "codePreamble.body is required"},
		{"imports not a string", `{"imports":1,"top":"","body":""}`, "codePreamble.imports must be a string"},
		{"top null", `{"imports":"","top":null,"body":""}`, "codePreamble.top must be a string"},
		{"version not a number", `{"version":"1","imports":"","top":"","body":""}`, "codePreamble.version must be a number"},
		{"compiledJs not a string", `{"imports":"","top":"","body":"","compiledJs":{}}`, "codePreamble.compiledJs must be a string"},
		{"part too long", `{"imports":"","top":"` + long(50_001) + `","body":""}`, "codePreamble.top must be 50000 characters or fewer"},
		{"astral part too long", `{"imports":"","top":"","body":"` + strings.Repeat("😀", 25_001) + `"}`, "codePreamble.body must be 50000 characters or fewer"},
		{"compiledJs too long", `{"imports":"","top":"","body":"","compiledJs":"` + long(150_001) + `"}`, "codePreamble.compiledJs must be 150000 characters or fewer"},
		{"program not an object", `{"imports":"","top":"","body":"","program":[1]}`, "codePreamble.program must be an object"},
		{"program too large", `{"imports":"","top":"","body":"","program":{"x":"` + long(100_000) + `"}}`, "codePreamble.program must be 100000 bytes or fewer"},
		{"payload too large", `{"imports":"","top":"","body":"","compiledJs":"` + long(250_000) + `"}`, "codePreamble must be 250000 bytes or fewer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCodePreamble(json.RawMessage(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateCodePreamble = %v, want error containing %q", err, tc.want)
			}
		})
	}
}
