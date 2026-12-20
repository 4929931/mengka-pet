// Package secure 提供敏感凭据（如 QQ 密码）的本地加密存储，避免数据库里明文保存密码。
//
// 采用 AES-256-GCM：密钥由本机机器标识（/etc/machine-id 等）派生，数据库文件即使被拷走，
// 离开本机也无法解密；密文与随机 nonce 一同保存，格式为 "v1:<base64(nonce|ciphertext)>"。
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"sync"
)

const prefix = "v1:"

// appSalt 是固定应用盐，与机器标识混合后再派生密钥，避免单纯依赖机器标识。
const appSalt = "qq-pet::mokant-credential::v1"

var (
	keyOnce sync.Once
	key32   []byte
	keyErr  error
)

// machineKey 读取本机稳定标识；Linux 优先 /etc/machine-id，其次 /proc/sys/kernel/random/boot_id。
func machineKey() string {
	for _, path := range []string{"/etc/machine-id", "/proc/sys/kernel/random/boot_id", "/etc/hostid"} {
		if data, err := os.ReadFile(path); err == nil {
			if s := strings.TrimSpace(string(data)); s != "" {
				return s
			}
		}
	}
	// 容器/极简环境可能没有机器标识：回退到固定值（仍优于明文，但安全性弱于机器标识）。
	return "qq-pet-default-machine-key"
}

func deriveKey() ([]byte, error) {
	keyOnce.Do(func() {
		sum := sha256.Sum256([]byte(appSalt + "::" + machineKey()))
		key32 = sum[:]
	})
	if len(key32) != 32 {
		return nil, errors.New("凭据密钥派生失败")
	}
	return key32, keyErr
}

// Encrypt 加密明文，返回 v1:<base64>；空串原样返回。
func Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	key, err := deriveKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt 解密 Encrypt 的结果；空串原样返回；非密文（兼容历史明文）原样返回。
func Decrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !strings.HasPrefix(value, prefix) {
		// 历史数据可能是明文，直接返回。
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, prefix))
	if err != nil {
		return "", err
	}
	key, err := deriveKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("密文长度不足")
	}
	nonce, sealed := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
