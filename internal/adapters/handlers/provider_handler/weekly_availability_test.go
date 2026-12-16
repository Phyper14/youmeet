// weekly_availability_test.go
package provider_handler

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"youmeet/internal/adapters/handlers"
)

// FuzzWeeklyAvailabilityWindowJSON checks the exact shape of an individual window in the request array.
func FuzzWeeklyAvailabilityWindowJSON(f *testing.F) {
	for _, body := range []string{
		"",
		`null`,
		`{"day_of_week":"monday","start_time":"09:10","end_time":"24:00"}`,
		`{"end_time":"\u0000","start_time":"09:10","day_of_week":"月曜日"}`,
		`{"day_of_week":"monday","start_time":"09:10"}`,
		`{"day_of_week":"monday","\u0064ay_of_week":"tuesday","start_time":"09:10","end_time":"24:00"}`,
		`{"day_of_week":"monday","start_time":"09:10","end_time":"24:00","revision":"0"}`,
		`{"day_of_week":"monday","start_time":"09:10","end_time":null}`,
		`{"day_of_week":"monday","start_time":910,"end_time":"24:00"}`,
		"{\"day_of_week\":\"\xff\",\"start_time\":\"09:10\",\"end_time\":\"24:00\"}",
	} {
		f.Add(body)
	}

	f.Fuzz(func(t *testing.T, body string) {
		if len(body) > handlers.BodyLimit {
			t.Skip()
		}
		want, valid := exactWindowJSON(body)
		var got WeeklyAvailabilityWindow
		err := json.Unmarshal([]byte(body), &got)
		if !valid {
			if err == nil {
				t.Fatalf("accepted an invalid window: %q", body)
			}
			return
		}
		if err != nil || got != want {
			t.Fatalf("window decoded to %+v and %v, want %+v", got, err, want)
		}
	})
}

func exactWindowJSON(body string) (WeeklyAvailabilityWindow, bool) {
	var fields map[string]*string
	if !utf8.ValidString(body) || json.Unmarshal([]byte(body), &fields) != nil || len(fields) != 3 {
		return WeeklyAvailabilityWindow{}, false
	}
	day, start, end := fields["day_of_week"], fields["start_time"], fields["end_time"]
	if day == nil || start == nil || end == nil || *day == "" || *start == "" || *end == "" {
		return WeeklyAvailabilityWindow{}, false
	}

	// Map decoding verifies shape but collapses duplicate keys. A flat object with
	// three string fields has exactly eight tokens: two delimiters and six strings.
	tokens := 0
	decoder := json.NewDecoder(strings.NewReader(body))
	for {
		if _, err := decoder.Token(); err != nil {
			if !errors.Is(err, io.EOF) || tokens != 8 {
				return WeeklyAvailabilityWindow{}, false
			}
			return WeeklyAvailabilityWindow{DayOfWeek: *day, StartTime: *start, EndTime: *end}, true
		}
		tokens++
	}
}
