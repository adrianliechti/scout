package uni

import "testing"

func TestNormalize(t *testing.T) {
	tests := []struct{ in, form, want string }{
		{"é", "NFC", "é"},
		{"é", "NFD", "é"},
		{"ẛ̣", "NFC", "ẛ̣"},
		{"ẛ̣", "NFD", "ẛ̣"},
		{"ẛ̣", "NFKC", "ṩ"},
		{"ẛ̣", "NFKD", "ṩ"},
		{"Å", "NFC", "Å"},   // ANGSTROM SIGN (singleton)
		{"̈́", "NFC", "̈́"},  // excluded
		{"한", "NFD", "한"}, // Hangul
		{"한", "NFC", "한"},
		{"ą́", "NFC", "ą́"},
		{"ﬁ", "NFKC", "fi"},
		{"①", "NFKD", "1"},
		{"abc", "NFC", "abc"},
	}
	for _, tt := range tests {
		if got := string(Normalize([]rune(tt.in), tt.form)); got != tt.want {
			t.Errorf("%s(%+q) = %+q, want %+q", tt.form, tt.in, got, tt.want)
		}
	}
}

func TestCase(t *testing.T) {
	if got := string(ToUpper([]rune("straße ﬅ"))); got != "STRASSE ST" {
		t.Errorf("ToUpper = %q", got)
	}
	tests := []struct{ in, want string }{
		{"ΟΔΟΣ", "οδος"},
		{"ΟΔΟΣ ΣΑ", "οδος σα"},
		{"Σ", "σ"},
		{"A᠎Σ", "a᠎ς"},
		{"\U0001D4A2Σ", "\U0001D4A2ς"},
		{"İ", "i̇"},
	}
	for _, tt := range tests {
		if got := string(ToLower([]rune(tt.in))); got != tt.want {
			t.Errorf("ToLower(%q) = %+q, want %+q", tt.in, got, tt.want)
		}
	}
}
