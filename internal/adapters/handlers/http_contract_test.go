// http_contract_test.go
package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const decoderContractBodyLimit = 4096

type decoderFuzzPayload struct {
	Value string `json:"value" binding:"required"`
}

// FuzzDecodeJSONDoesNotPanic protects the request path from malformed input.
func FuzzDecodeJSONDoesNotPanic(f *testing.F) {
	for _, body := range []string{
		"",
		`{"value":"booking"}`,
		`{"value":"予約🌱"}`,
		`{"value":"\u0000"}`,
		"{\"value\":\"\x00\"}",
		"{\"value\":\"\xff\"}",
		`{"value":"` + strings.Repeat("a", decoderContractBodyLimit-len(`{"value":""}`)) + `"}`,
	} {
		f.Add(body)
	}
	engine := gin.New()

	f.Fuzz(func(t *testing.T, body string) {
		defer func() {
			if caught := recover(); caught != nil {
				t.Fatalf("decoder panicked: %v", caught)
			}
		}()
		_, _ = decodeFuzzRequest(engine, body)
	})
}

// FuzzDecodeJSONContract preserves the strict object contract and round-trip values.
func FuzzDecodeJSONContract(f *testing.F) {
	for _, value := range []string{"booking", "予約🌱", "\x00", "nested \"quote\" \\"} {
		f.Add(value)
	}
	engine := gin.New()

	f.Fuzz(func(t *testing.T, value string) {
		if value == "" || len(value) > 256 || !utf8.ValidString(value) {
			t.Skip()
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("encode test value: %v", err)
		}
		valid := `{"value":` + string(encoded) + "}"
		got, err := decodeFuzzRequest(engine, valid)
		if err != nil || got.Value != value {
			t.Fatalf("round trip got (%q, %v), want (%q, nil)", got.Value, err, value)
		}
		atLimit := valid + strings.Repeat(" ", decoderContractBodyLimit-len(valid))
		got, err = decodeFuzzRequest(engine, atLimit)
		if err != nil || got.Value != value {
			t.Errorf("%d-byte body got (%q, %v), want (%q, nil)", len(atLimit), got.Value, err, value)
		}

		for _, tc := range []struct {
			name string
			body string
		}{
			{"duplicate key", `{"value":` + string(encoded) + `,"\u0076alue":` + string(encoded) + "}"},
			{"unknown key", `{"value":` + string(encoded) + `,"other":null}`},
			{"invalid UTF-8", valid[:len(valid)-2] + "\xff\"}"},
			{"malformed object", valid[:len(valid)-1]},
			{"trailing JSON", valid + "{}"},
			{"missing required field", "{}"},
			{"empty required field", `{"value":""}`},
			{"body limit exceeded", atLimit + " "},
		} {
			if got, err := decodeFuzzRequest(engine, tc.body); err == nil {
				t.Errorf("%s accepted with value %q", tc.name, got.Value)
			}
		}
	})
}

func decodeFuzzRequest(engine *gin.Engine, body string) (decoderFuzzPayload, error) {
	ctx := gin.CreateTestContextOnly(httptest.NewRecorder(), engine)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	var payload decoderFuzzPayload
	err := DecodeJSON(ctx, &payload, "value")
	return payload, err
}
