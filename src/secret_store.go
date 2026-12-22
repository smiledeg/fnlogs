package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 配置里的敏感项（AI API Key、写入 Token、直连访问密码、SMTP 密码）在磁盘上加密保存。
// 主密钥为应用数据目录下的 secret.key（32 字节随机、权限 0600），加密算法 AES-256-GCM。
// 旧版明文值在加载时兼容读取，下次保存自动写成 enc:v1:... 密文；secret.key 丢失则这些项会解密失败并需重新填写。

const (
	secretEncPrefix = "enc:v1:"
	secretKeyFile   = "secret.key"
)

var secretAAD = []byte("fnlogs-config-secret-v1")

var (
	secretKeyOnce sync.Once
	secretKeyVal  []byte
	secretKeyErr  error
)

func masterSecretKey() ([]byte, error) {
	secretKeyOnce.Do(func() {
		p := filepath.Join(varDir, secretKeyFile)
		if b, err := os.ReadFile(p); err == nil {
			if k, err2 := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b))); err2 == nil && len(k) == 32 {
				secretKeyVal = k
				return
			}
		}
		k := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, k); err != nil {
			secretKeyErr = err
			return
		}
		if err := os.MkdirAll(varDir, 0o750); err != nil {
			secretKeyErr = err
			return
		}
		if err := os.WriteFile(p, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
			secretKeyErr = err
			return
		}
		secretKeyVal = k
	})
	return secretKeyVal, secretKeyErr
}

func encryptSecret(plain string) string {
	if plain == "" || strings.HasPrefix(plain, secretEncPrefix) {
		return plain
	}
	k, err := masterSecretKey()
	if err != nil {
		log.Printf("读取 secret.key 失败，该密钥暂以明文保存: %v", err)
		return plain
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		log.Printf("初始化加密失败: %v", err)
		return plain
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		log.Printf("初始化加密失败: %v", err)
		return plain
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		log.Printf("生成随机数失败: %v", err)
		return plain
	}
	ct := gcm.Seal(nonce, nonce, []byte(plain), secretAAD)
	return secretEncPrefix + base64.StdEncoding.EncodeToString(ct)
}

func decryptSecret(stored string) string {
	if stored == "" || !strings.HasPrefix(stored, secretEncPrefix) {
		return stored // 旧版明文，原样使用
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, secretEncPrefix))
	if err != nil {
		log.Printf("配置密钥格式不对，已忽略")
		return ""
	}
	k, err := masterSecretKey()
	if err != nil {
		log.Printf("读取 secret.key 失败，无法解密配置密钥: %v", err)
		return ""
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return ""
	}
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], secretAAD)
	if err != nil {
		log.Printf("解密配置中的密钥失败（secret.key 与配置不匹配？需重新填写该密钥）")
		return ""
	}
	return string(pt)
}

func encryptCfgSecrets(c Config) Config {
	c.IngestToken = encryptSecret(c.IngestToken)
	c.WebPass = encryptSecret(c.WebPass)
	c.SMTPPass = encryptSecret(c.SMTPPass)
	c.AIAPIKey = encryptSecret(c.AIAPIKey)
	return c
}

func decryptCfgSecrets(c *Config) {
	c.IngestToken = decryptSecret(c.IngestToken)
	c.WebPass = decryptSecret(c.WebPass)
	c.SMTPPass = decryptSecret(c.SMTPPass)
	c.AIAPIKey = decryptSecret(c.AIAPIKey)
}
