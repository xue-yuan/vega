package utils

import "testing"

func TestGenerateRandomHash(t *testing.T) {
	lengths := []int{7, 10, 15}

	for _, length := range lengths {
		hash, err := GenerateRandomHash(length)
		if err != nil {
			t.Fatalf("Failed to generate random hash of length %d: %v", length, err)
		}

		if len(hash) != length {
			t.Errorf("Expected length %d, got %d", length, len(hash))
		}

		for _, char := range hash {
			if !isCharInCharset(char) {
				t.Errorf("Generated hash contains invalid character: %c", char)
			}
		}
	}
}

func TestCharsetHasNoDuplicates(t *testing.T) {
	seen := map[rune]bool{}
	for _, c := range charset {
		if seen[c] {
			t.Errorf("Charset contains duplicate character: %c", c)
		}
		seen[c] = true
	}

	if len(charset) != 62 {
		t.Errorf("Expected 62 characters (a-z, A-Z, 0-9), got %d", len(charset))
	}
}

func isCharInCharset(char rune) bool {
	for _, c := range charset {
		if c == char {
			return true
		}
	}
	return false
}
