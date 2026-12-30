package protocol

import "testing"

func TestParseBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://Status.Example.com/":   "https://status.example.com",
		"https://example.com:443":       "https://example.com",
		"http://localhost:8090":         "http://localhost:8090",
		"http://[::1]:8090":             "http://[::1]:8090",
		"http://example.com":            "",
		"http://localhost.evil.example": "",
		"https://user:pw@example.com":   "",
		"https://example.com/path":      "",
		"ftp://example.com":             "",
		"example.com":                   "",
	} {
		got, err := ParseBaseURL(in, false)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("ParseBaseURL(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ParseBaseURL("http://10.0.0.2:8090", true); err != nil {
		t.Error(err)
	}
}
