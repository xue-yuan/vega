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

func isCharInCharset(char rune) bool {
	for _, c := range charset {
		if c == char {
			return true
		}
	}
	return false
}
