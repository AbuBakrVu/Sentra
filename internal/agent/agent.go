//go:build linux || windows

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sentra/internal/proto"
)

type Config struct {
	Server   string   `json:"server"` // https://192.168.1.10
	Pin      string   `json:"pin"`    // sha256 SPKI сертификата сервера, base64
	HostID   string   `json:"host_id"`
	Key      string   `json:"key"`
	Interval int      `json:"interval"` // секунды
	Services []string `json:"windows_services,omitempty"`
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if err := validateServerURL(c.Server); err != nil {
		return nil, err
	}
	if c.Interval <= 0 {
		c.Interval = 30
	}
	return &c, nil
}

func (c *Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(path, b)
}

func writePrivateFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".sentra-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// SPKIPin считает отпечаток публичного ключа в формате curl --pinnedpubkey.
func SPKIPin(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.StdEncoding.EncodeToString(h[:])
}

// NewClient проверяет системную цепочку доверия или явно заданный ключ Sentra.
func NewClient(pin string) *http.Client {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if pin != "" {
		tlsCfg.InsecureSkipVerify = true // проверка ниже, по отпечатку ключа
		tlsCfg.VerifyPeerCertificate = func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("сервер не прислал сертификат")
			}
			cert, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			if got := SPKIPin(cert); got != pin {
				return fmt.Errorf("отпечаток сертификата сервера не совпадает: %s", got)
			}
			return nil
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tlsCfg
	tr.Proxy = nil // агент ходит на сервер в локальной сети напрямую
	return &http.Client{Transport: tr, Timeout: 20 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
}

func validateServerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return errors.New("адрес Sentra должен быть URL HTTPS без параметров и учётных данных")
	}
	return nil
}

// Enroll регистрирует агент на сервере по токену подключения.
func Enroll(server, token, pin, version, cfgPath string, services []string) error {
	server = strings.TrimRight(server, "/")
	if err := validateServerURL(server); err != nil {
		return err
	}
	cl := NewClient(pin)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	inv := Inventory(ctx, version)
	if inv.MachineID == "" && inv.OS == "windows" {
		return errors.New("не удалось прочитать идентификатор Windows (MachineGuid)")
	}
	body, _ := json.Marshal(proto.RegisterRequest{Token: token, Inventory: inv})
	resp, err := cl.Post(server+"/api/agent/register", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("сервер отказал в регистрации: %s %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var rr proto.RegisterResponse
	if err := json.NewDecoder(resp.Body).Decode(&rr); err != nil {
		return err
	}
	if rr.HostID == "" || rr.Key == "" {
		return errors.New("Sentra не вернула данные регистрации агента")
	}
	cfg := &Config{Server: server, Pin: pin, HostID: rr.HostID, Key: rr.Key, Interval: 30, Services: services}
	return cfg.Save(cfgPath)
}

// Run — основной цикл: собрать метрики, отправить, подождать.
func Run(ctx context.Context, cfg *Config, version, cfgPath string) error {
	cl := NewClient(cfg.Pin)
	col := NewCollector()
	platform := newPlatformRun(cfgPath, cfg)
	interval := time.Duration(cfg.Interval) * time.Second
	log.Printf("sentra-agent %s: сервер %s, интервал %s", version, cfg.Server, interval)

	// первый сбор через 5 секунд, чтобы скорости CPU и сети посчитались
	timer := time.NewTimer(5 * time.Second)
	cycle := 0
	var lastErr string
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		batch := proto.MetricsBatch{Samples: col.Collect(ctx, cfg.Services), Timestamp: time.Now().UnixMilli()}
		if cycle%20 == 0 && len(batch.Samples) > 0 { // опись раз в ~10 минут
			inv := col.inventory(ctx, version)
			batch.Inventory = &inv
		}
		if len(batch.Samples) > 0 {
			if err := push(ctx, cl, cfg, &batch); err != nil {
				if ctx.Err() == nil && err.Error() != lastErr {
					log.Printf("ошибка отправки: %v", err)
				}
				lastErr = err.Error()
			} else if lastErr != "" {
				log.Printf("связь с сервером восстановлена")
				lastErr = ""
			}
		}
		platform.poll(ctx, cl, cfg)
		cycle++
		timer.Reset(interval)
	}
}

func push(ctx context.Context, cl *http.Client, cfg *Config, b *proto.MetricsBatch) error {
	return post(ctx, cl, cfg, "/api/agent/metrics", b)
}

func post(ctx context.Context, cl *http.Client, cfg *Config, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", cfg.Server+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.HostID+":"+cfg.Key)
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusNoContent && (path != "/api/agent/metrics" || resp.StatusCode != http.StatusOK) {
		return fmt.Errorf("сервер ответил %s", resp.Status)
	}
	return nil
}
