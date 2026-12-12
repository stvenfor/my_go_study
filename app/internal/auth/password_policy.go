// password_policy.go 密码策略与哈希。
//
// 策略：≥10 个字符、≤72 字节（bcrypt 上限）、含字母与数字、非弱口令。
// 哈希：bcrypt cost 12；历史 cost<12 的哈希在登录成功时惰性升级。
package auth

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"app/internal/shared"
	"golang.org/x/crypto/bcrypt"
)

const (
	// PasswordMinLength 最小字符数（按 rune 计）。
	PasswordMinLength = 10
	// PasswordMaxBytes bcrypt 只取前 72 字节，超长直接拒绝避免静默截断。
	PasswordMaxBytes = 72
	// bcryptCost 当前要求的 bcrypt cost。
	bcryptCost = 12
)

// weakPasswords 常见弱口令（小写比较）。
var weakPasswords = map[string]struct{}{
	"123456":       {},
	"123456789":    {},
	"1234567890":   {},
	"password":     {},
	"password1":    {},
	"password123":  {},
	"qwerty123":    {},
	"qwertyuiop":   {},
	"abc123456":    {},
	"iloveyou":     {},
	"admin123":     {},
	"welcome123":   {},
	"letmein123":   {},
	"1qaz2wsx3edc": {},
	"aa123456789":  {},
	"123456789a":   {},
	"passw0rd":     {},
	"p@ssw0rd":     {},
	"qazwsxedc":    {},
	"woaini1314":   {},
	"a123456789":   {},
	"123456abc":    {},
}

// ValidatePassword 校验密码策略；不满足返回 ErrWeakPassword。
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < PasswordMinLength {
		return shared.ErrWeakPassword
	}
	if len(password) > PasswordMaxBytes {
		return shared.ErrWeakPassword
	}
	var hasLetter, hasDigit, hasSymbol bool
	for _, r := range password {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSymbol = true
		}
	}
	if !hasLetter || (!hasDigit && !hasSymbol) {
		return shared.ErrWeakPassword
	}
	if _, weak := weakPasswords[strings.ToLower(password)]; weak {
		return shared.ErrWeakPassword
	}
	return nil
}

// HashPassword 使用当前 cost 计算密码哈希。
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// PasswordNeedsRehash 判断历史哈希的 cost 是否低于当前要求（登录成功后惰性升级）。
func PasswordNeedsRehash(hash string) bool {
	cost, err := bcrypt.Cost([]byte(hash))
	if err != nil {
		return false
	}
	return cost < bcryptCost
}
