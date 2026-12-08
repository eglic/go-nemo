// SPDX-License-Identifier: MIT

package engine

import (
	"crypto/rand"
	"fmt"
	"math"
	"math/big"
	"strings"
)

const (
	CipherAlgorithm     = "nss-cipher/1"
	cipherDefaultLength = 12
	cipherMinLength     = 4
	cipherMaxLength     = 64
)

const cipherCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

var commonPasswords = map[string]int{
	"password": 1, "123456": 2, "12345678": 3, "qwerty": 4, "abc123": 5,
	"111111": 6, "123123": 7, "admin": 8, "letmein": 9, "welcome": 10,
	"monkey": 11, "dragon": 12, "football": 13, "iloveyou": 14, "master": 15,
	"sunshine": 16, "princess": 17, "login": 18, "passw0rd": 19, "starwars": 20,
}

func generateCipher(length int) (string, error) {
	if length == 0 {
		length = cipherDefaultLength
	}
	if length < cipherMinLength || length > cipherMaxLength {
		return "", fmt.Errorf("cipher length must be between %d and %d", cipherMinLength, cipherMaxLength)
	}
	var b strings.Builder
	b.Grow(length)
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(cipherCharset))))
		if err != nil {
			return "", err
		}
		b.WriteByte(cipherCharset[n.Int64()])
	}
	return b.String(), nil
}

// evaluateCipher returns an estimated guess entropy in bits. It is deliberately
// a lightweight heuristic, not a proof of strength. The algorithm version is
// part of the result contract.
func evaluateCipher(s string) float64 {
	if s == "" {
		return 0
	}
	lower := strings.ToLower(s)
	if rank, ok := commonPasswords[lower]; ok {
		return round2(math.Log2(float64(rank * 100)))
	}
	classes := 0
	hasLower, hasUpper, hasDigit, hasSymbol := false, false, false, false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= '0' && r <= '9':
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	if hasLower {
		classes += 26
	}
	if hasUpper {
		classes += 26
	}
	if hasDigit {
		classes += 10
	}
	if hasSymbol {
		classes += 33
	}
	if classes == 0 {
		classes = 1
	}
	entropy := float64(len([]rune(s))) * math.Log2(float64(classes))

	unique := map[rune]bool{}
	for _, r := range s {
		unique[r] = true
	}
	if len(unique) < len([]rune(s)) {
		entropy *= float64(len(unique)) / float64(len([]rune(s)))
	}
	if isSequentialCipher(lower) || isRepeatedCipher(lower) {
		entropy = math.Min(entropy, math.Log2(1000))
	}
	if entropy < 0 {
		entropy = 0
	}
	return round2(entropy)
}

func isSequentialCipher(s string) bool {
	r := []rune(s)
	if len(r) < 3 {
		return false
	}
	asc, desc := true, true
	for i := 1; i < len(r); i++ {
		if r[i] != r[i-1]+1 {
			asc = false
		}
		if r[i] != r[i-1]-1 {
			desc = false
		}
	}
	return asc || desc
}

func isRepeatedCipher(s string) bool {
	r := []rune(s)
	for i := 1; i < len(r); i++ {
		if r[i] != r[0] {
			return false
		}
	}
	return len(r) > 1
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
