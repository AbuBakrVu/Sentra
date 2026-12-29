package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sentra/internal/proto"
)

// Проверочные значения из RFC 6238 (SHA-1), последние 6 цифр.
func TestTOTPVectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 20000000000: "353130"} {
		if got := totpCode(secret, unix/totpStep); got != want {
			t.Errorf("%d: %s, нужно %s", unix, got, want)
		}
	}
	now := time.Unix(1234567890, 0)
	if _, ok := totpMatch(secret, "005924", now.Add(30*time.Second)); !ok {
		t.Error("код соседнего шага должен подходить")
	}
	if _, ok := totpMatch(secret, "005924", now.Add(90*time.Second)); ok {
		t.Error("старый код подошёл")
	}
}

func TestVault(t *testing.T) {
	dir := t.TempDir()
	v, created, err := openVault(dir)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, vaultKeyFile)); fi.Mode().Perm() != 0o600 {
		t.Errorf("права на ключ: %v", fi.Mode())
	}
	sealed := v.seal([]byte("cisco"), "host:a")
	if sealed == v.seal([]byte("cisco"), "host:a") {
		t.Error("одинаковые пароли видны по одинаковому шифртексту")
	}
	again, created, err := openVault(dir)
	if err != nil || created {
		t.Fatal(created, err)
	}
	if got, err := again.open(sealed, "host:a"); err != nil || string(got) != "cisco" {
		t.Errorf("%q %v", got, err)
	}
	if _, err := again.open(sealed, "host:b"); err == nil {
		t.Error("запись открылась для другого устройства")
	}
	other, _, _ := openVault(t.TempDir())
	if _, err := other.open(sealed, "host:a"); err == nil {
		t.Error("запись открылась чужим ключом")
	}
	os.WriteFile(filepath.Join(dir, vaultKeyFile), []byte("мусор"), 0o600)
	if _, _, err := openVault(dir); err == nil {
		t.Error("повреждённый ключ принят")
	}
}

func TestDeviceCredentials(t *testing.T) {
	c, ids, st := roleServer(t)
	id, _, err := st.RegisterHost(proto.Inventory{Hostname: "core-sw", MachineID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/hosts/" + id
	do := func(as, method, p, body string, want int) map[string]any {
		t.Helper()
		res := c.do(as, method, p, body)
		if res.Code != want {
			t.Fatalf("%s %s от %s: %d, нужно %d: %s", method, p, as, res.Code, want, res.Body)
		}
		var out map[string]any
		json.Unmarshal(res.Body.Bytes(), &out)
		return out
	}

	// описание видят все, меняет инженер, название при этом не трогаем
	do("engineer", "PATCH", path, `{"note":" Стойка 2, юнит 14 "}`, 200)
	if h := do("viewer", "GET", path, "", 200); h["note"] != "Стойка 2, юнит 14" || h["name"] != "core-sw" {
		t.Errorf("описание: %v, название: %v", h["note"], h["name"])
	}
	do("engineer", "PATCH", path, `{"note":"`+strings.Repeat("я", 2001)+`"}`, 400)
	do("engineer", "PATCH", "/api/hosts/none", `{"note":"x"}`, 404)

	do("engineer", "PUT", path+"/credentials", `{"login":"a","password":""}`, 400)
	do("engineer", "PUT", path+"/credentials", `{"login":"netadmin","password":"S3cret-пароль"}`, 200)
	var raw string
	st.db.QueryRow(`SELECT data FROM device_credentials WHERE host_id=?`, id).Scan(&raw)
	if raw == "" || strings.Contains(raw, "netadmin") || strings.Contains(raw, "S3cret") {
		t.Errorf("в базе не шифртекст: %q", raw)
	}
	info := c.do("admin", "GET", path+"/credentials", "").Body.String()
	if !strings.Contains(info, `"saved":true`) || strings.Contains(info, "netadmin") {
		t.Errorf("сведения о доступе: %s", info)
	}

	// без двухфакторной проверки доступ не открыть
	if out := do("engineer", "POST", path+"/credentials/reveal", `{"code":"000000"}`, 409); out["code"] != "2fa_off" {
		t.Errorf("ответ без 2FA: %v", out)
	}
	do("engineer", "POST", "/api/2fa/setup", `{"password":"wrong"}`, 400)
	secret, _ := totpEnc.DecodeString(do("engineer", "POST", "/api/2fa/setup", `{"password":"`+testPass+`"}`, 200)["secret"].(string))
	// код на delta шагов от начала проверки: смена шага посреди теста не мешает
	base := time.Now().Unix() / totpStep
	code := func(delta int64) string {
		return fmt.Sprintf(`{"code":%q,"password":%q}`, totpCode(secret, base+delta), testPass)
	}
	do("engineer", "POST", path+"/credentials/reveal", code(0), 409) // секрет ещё не подтверждён
	do("engineer", "POST", "/api/2fa/confirm", code(-1), 200)
	do("engineer", "POST", "/api/2fa/setup", `{"password":"`+testPass+`"}`, 409) // чужой телефон поверх не привязать

	if out := do("engineer", "POST", path+"/credentials/reveal", code(0), 200); out["login"] != "netadmin" || out["password"] != "S3cret-пароль" {
		t.Errorf("доступ: %v", out)
	}
	do("engineer", "POST", path+"/credentials/reveal", code(0), 400)  // повтор кода
	do("engineer", "POST", path+"/credentials/reveal", code(20), 400) // неверный код
	do("admin", "POST", path+"/credentials/reveal", code(1), 409)     // код другого человека
	do("viewer", "POST", path+"/credentials/reveal", code(1), 403)

	// подбор останавливается, и верный пароль счётчик кодов не обнуляет
	for range totpTries {
		c.do("engineer", "POST", "/api/2fa/disable", code(20))
	}
	do("engineer", "POST", path+"/credentials/reveal", code(1), 429)

	// администратор сбрасывает проверку, доступ при этом остаётся закрытым
	do("admin", "DELETE", fmt.Sprintf("/api/users/%d/2fa", ids["engineer"]), "", 200)
	do("engineer", "POST", path+"/credentials/reveal", code(1), 409)

	do("engineer", "DELETE", path, "", 200)
	if _, err := st.Credentials(id); err == nil {
		t.Error("доступ остался после удаления устройства")
	}
}

func TestResetTwoFactorCommand(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "sentra.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.CreateUser("admin", testPass, roleAdmin)
	st.db.Exec(`UPDATE users SET totp_secret='x'`)
	if err := ResetTwoFactor(dir, "nobody"); err == nil {
		t.Error("нет ошибки для неизвестного логина")
	}
	if err := ResetTwoFactor(dir, "admin"); err != nil {
		t.Fatal(err)
	}
	if u, _ := st.Users(); u[0].TwoFactor {
		t.Error("проверка не сброшена")
	}
}
