package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Шифрование логинов и паролей устройств: AES-256-GCM. Ключ лежит отдельным
// файлом рядом с базой, поэтому одной копии базы для чтения паролей мало.

const vaultKeyFile = "secrets.key"

var errVault = errors.New("не удалось расшифровать: данные сохранены с другим ключом шифрования")

type vault struct{ aead cipher.AEAD }

// openVault читает ключ, а при первом запуске создаёт его.
func openVault(dir string) (v *vault, created bool, err error) {
	path := filepath.Join(dir, vaultKeyFile)
	raw, err := os.ReadFile(path)
	var key []byte
	switch {
	case errors.Is(err, fs.ErrNotExist):
		key = make([]byte, 32)
		rand.Read(key)
		if err := writeKey(path, base64.StdEncoding.EncodeToString(key)+"\n"); err != nil {
			return nil, false, err
		}
		created = true
	case err != nil:
		return nil, false, err
	default:
		key, err = base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != 32 {
			return nil, false, fmt.Errorf("файл %s повреждён, восстановите его из резервной копии", path)
		}
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, false, err
	}
	aead, err := cipher.NewGCM(block)
	return &vault{aead}, created, err
}

// writeKey пишет через временный файл: обрыв питания не оставит половину ключа.
func writeKey(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), vaultKeyFile+".*") // права 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// seal шифрует. owner привязывает запись к владельцу: переставить её в базе
// другому устройству или пользователю не выйдет.
func (v *vault) seal(plain []byte, owner string) string {
	nonce := make([]byte, v.aead.NonceSize())
	rand.Read(nonce)
	return "v1:" + base64.StdEncoding.EncodeToString(v.aead.Seal(nonce, nonce, plain, []byte(owner)))
}

func (v *vault) open(sealed, owner string) ([]byte, error) {
	text, ok := strings.CutPrefix(sealed, "v1:")
	raw, err := base64.StdEncoding.DecodeString(text)
	n := v.aead.NonceSize()
	if !ok || err != nil || len(raw) < n {
		return nil, errVault
	}
	plain, err := v.aead.Open(nil, raw[:n], raw[n:], []byte(owner))
	if err != nil {
		return nil, errVault
	}
	return plain, nil
}
