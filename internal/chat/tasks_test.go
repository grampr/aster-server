package chat

import "testing"

func TestChannelTaskDate(t *testing.T) {
	for _, input := range []string{"2024-02-29", "0001-01-01", "9999-12-31"} {
		if !validTaskDate(input) {
			t.Errorf("valid date rejected: %q", input)
		}
	}
	for _, input := range []string{"", "0000-01-01", "2026-02-29", "2024-2-09", "2024-02-9", "2024-02-09T00:00:00Z", "2024-02-09 ", "10000-01-01"} {
		if validTaskDate(input) {
			t.Errorf("invalid date accepted: %q", input)
		}
	}
}
