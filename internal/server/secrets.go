package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	MinPasswordLen = 12
	maxPasswordLen = 1024

	argonTime    = 2
	argonMemory  = 19 * 1024 // KiB
	argonThreads = 1
)

func randomToken(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b) // Go 1.24 起不会返回错误
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken 用于高熵随机密钥，普通 SHA-256 足够；密码必须用 HashPassword。
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func csrfToken(session string) string { return hashToken("csrf:" + session) }

func checkPasswordRules(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLen {
		return fmt.Errorf("密码至少需要 %d 个字符", MinPasswordLen)
	}
	if len(password) > maxPasswordLen {
		return errors.New("密码过长")
	}
	return nil
}

func HashPassword(password string) (string, error) {
	if err := checkPasswordRules(password); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// verifyPassword 对任何解析错误都返回 false。
func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	var memory, time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil || time == 0 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) != 32 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, time, memory, threads, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}
