package store

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const PasswordIterations = 310000

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is unrecoverable for authentication/session safety.
		panic("系统随机数源不可用: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func RandomToken(n int) string { return randomHex(n) }

func ValidatePassword(password string) error {
	if !utf8.ValidString(password) {
		return errors.New("密码必须是有效的 UTF-8 文本")
	}
	n := utf8.RuneCountInString(password)
	if n < 8 {
		return errors.New("密码至少需要 8 个字符")
	}
	if len(password) > 256 || strings.TrimSpace(password) == "" {
		return errors.New("密码过长或仅包含空白字符")
	}
	return nil
}

func HashPassword(password string) (*Admin, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	iter := PasswordIterations
	key, err := pbkdf2.Key(sha256.New, password, salt, iter, 32)
	if err != nil {
		return nil, err
	}
	return &Admin{
		PasswordHash: base64.RawStdEncoding.EncodeToString(key),
		Salt:         base64.RawStdEncoding.EncodeToString(salt),
		Iterations:   iter,
		CreatedAt:    time.Now().UTC(),
	}, nil
}

func VerifyPassword(password string, admin Admin) bool {
	salt, err := base64.RawStdEncoding.DecodeString(admin.Salt)
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(admin.PasswordHash)
	if err != nil || admin.Iterations <= 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, admin.Iterations, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}
