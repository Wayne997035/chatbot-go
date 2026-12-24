package config

import (
	"chatbot-go/internal/crypto"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// 本檔的 keyset 與 ENC 值全部在執行期現產（GenerateKeySet / EncryptValue），不寫任何字面值；也不用 t.Log 印任何機密.

const (
	msgPlaintext  = `msg="config has plaintext secrets"`
	msgKeysetGone = `config keyset is empty`
	msgNotPrimary = `msg="config secrets not on primary key"`
	msgLegacy     = `msg="config field uses legacy ENC format, run cmd/secrets reencrypt"`
)

// requiredPlain 是 production 必要的 7 個機敏欄位（AI 金鑰為選填，預設留空）.
func requiredPlain() map[string]string {
	return map[string]string{
		"MONGO_URI":           "mongodb://SENTINEL-mongo-host:27017/db",
		"REDIS_ADDR":          "SENTINEL-redis-host:6379",
		"REDIS_PASSWORD":      "SENTINEL-redis-pw",
		"LINE_CHANNEL_SECRET": "SENTINEL-line-secret",
		"LINE_CHANNEL_TOKEN":  "SENTINEL-line-token",
		"CWA_AUTH_KEY":        "SENTINEL-cwa-key",
		"ADMIN_TOKEN":         "SENTINEL-admin-token-0123456789abcdef0123",
	}
}

func newKeyset(t *testing.T, n int) string {
	t.Helper()
	ks, err := crypto.GenerateKeySet(n)
	if err != nil {
		t.Fatalf("GenerateKeySet: %v", err)
	}
	return ks
}

func pathOf(t *testing.T, env string) string {
	t.Helper()
	for _, sf := range SecretFields {
		if sf.Env == env {
			return sf.Path
		}
	}
	t.Fatalf("unknown secret env %q", env)
	return ""
}

// encryptAs 以 keyset 為某個 env 的欄位路徑加密.
func encryptAs(t *testing.T, ks, env, plain string) string {
	t.Helper()
	enc, err := crypto.EncryptValue(plain, ks, pathOf(t, env))
	if err != nil {
		t.Fatalf("EncryptValue(%s): %v", env, err)
	}
	return enc
}

// buildEnv 把 plains 每個欄位以 SecretFields 的路徑加密；plainEnvs 內的保持明文.
func buildEnv(t *testing.T, ks string, plains map[string]string, plainEnvs ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, sf := range SecretFields {
		plain, ok := plains[sf.Env]
		if !ok {
			continue
		}
		if containsString(plainEnvs, sf.Env) {
			out[sf.Env] = plain
			continue
		}
		enc, err := crypto.EncryptValue(plain, ks, sf.Path)
		if err != nil {
			t.Fatalf("EncryptValue(%s): %v", sf.Env, err)
		}
		out[sf.Env] = enc
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// useProductionYAML 把真實的 configs/production.yaml 複製到暫存目錄並切過去，清掉所有機敏 env，APP_ENV=production.
func useProductionYAML(t *testing.T) {
	t.Helper()
	realConfigs, err := filepath.Abs(filepath.Join("..", "..", "..", "configs"))
	if err != nil {
		t.Fatalf("abs configs dir: %v", err)
	}
	dir := t.TempDir()
	// 以符號連結指向真實的 configs 目錄：測的就是入庫的那份 production.yaml，不複製、不改動.
	if err := os.Symlink(realConfigs, filepath.Join(dir, "configs")); err != nil {
		t.Fatalf("symlink configs: %v", err)
	}
	t.Chdir(dir)
	t.Setenv("APP_ENV", "production")
	for _, sf := range SecretFields {
		t.Setenv(sf.Env, "")
	}
	t.Setenv("CRYPTO_KEYSET", "")
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "")
}

func setEnv(t *testing.T, envs map[string]string) {
	t.Helper()
	for k, v := range envs {
		t.Setenv(k, v)
	}
}

func loadCaptured(t *testing.T) (*Config, string, error) {
	t.Helper()
	logs := captureLogs(t)
	c, err := Load()
	return c, logs.String(), err
}

func assertNoSecrets(t *testing.T, text string, plains map[string]string, extra ...string) {
	t.Helper()
	for env, plain := range plains {
		if strings.Contains(text, plain) {
			t.Errorf("output leaks the value of %s", env)
		}
	}
	for _, secret := range extra {
		if secret != "" && strings.Contains(text, secret) {
			t.Error("output leaks a secret passed as extra")
		}
	}
}

// [F34-37] production.yaml 的 admin_token 為 ENC 時被解開，32 字元長度驗證作用在解密後.
func TestLoad_DecryptsAdminToken(t *testing.T) {
	useProductionYAML(t)
	ks := newKeyset(t, 2)
	plains := requiredPlain()
	setEnv(t, buildEnv(t, ks, plains))
	t.Setenv("CRYPTO_KEYSET", ks)

	c, _, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Security.AdminToken != plains["ADMIN_TOKEN"] {
		t.Fatal("admin token was not decrypted")
	}
}

// [F1210-01] 查紀錄白名單:以 ai.lookup_user_ids 加密的 ENC 解得開並成為名單;別的欄位的密文 → 啟動失敗只帶路徑;
// 明文 → 明文警告點名 AI_LOOKUP_USER_IDS、不帶值. userId 一律假值.
func TestLoad_LookupUserIDsEncryptable(t *testing.T) {
	const fakeIDs = "U0123456789abcdef0123456789abcdef,Uabc1"
	ks := newKeyset(t, 2)

	useProductionYAML(t)
	envs := buildEnv(t, ks, requiredPlain())
	envs["AI_LOOKUP_USER_IDS"] = encryptAs(t, ks, "AI_LOOKUP_USER_IDS", fakeIDs)
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)
	c, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.AI.LookupUserIDs != fakeIDs {
		t.Fatalf("LookupUserIDs = %q, want the decrypted list", c.AI.LookupUserIDs)
	}
	if strings.Contains(logs, msgPlaintext) {
		t.Errorf("encrypted lookup ids must not warn as plaintext; logs: %s", logs)
	}

	// 別的欄位的密文(PR #54 部署失敗的形狀)→ 啟動失敗,錯誤只帶路徑、不帶密文.
	swapped := encryptAs(t, ks, "LINE_CHANNEL_TOKEN", fakeIDs)
	t.Setenv("AI_LOOKUP_USER_IDS", swapped)
	if _, _, err := loadCaptured(t); err == nil || !strings.Contains(err.Error(), "ai.lookup_user_ids") || strings.Contains(err.Error(), swapped) {
		t.Fatalf("err = %v, want a failure naming ai.lookup_user_ids without the ciphertext", err)
	}

	// 明文 → 明文警告點名欄位名,值不進 log.
	t.Setenv("AI_LOOKUP_USER_IDS", fakeIDs)
	_, logs, err = loadCaptured(t)
	if err != nil {
		t.Fatalf("Load plaintext: %v", err)
	}
	if !strings.Contains(logs, msgPlaintext) || !strings.Contains(logs, "AI_LOOKUP_USER_IDS") {
		t.Errorf("plaintext lookup ids must be named in the plaintext warning; logs: %s", logs)
	}
	assertNoSecrets(t, logs, map[string]string{"AI_LOOKUP_USER_IDS": fakeIDs})
}

// [F34-37] keyset 本身是 ENC → 啟動錯誤，且檢查在 ValidateKeySet 之前（訊息才會是這句）.
func TestLoad_KeysetItselfENC_Rejected(t *testing.T) {
	ks := newKeyset(t, 2)
	for name, value := range map[string]string{
		"encrypted keyset":  encryptAs(t, ks, "ADMIN_TOKEN", "x"),
		"ENC wrapping KMS":  "ENC(KMS(x))",
		"ENC with spaces":   "  ENC(v1:AAAA)  ",
		"bare ENC brackets": "ENC()",
	} {
		t.Run(name, func(t *testing.T) {
			useProductionYAML(t)
			setEnv(t, buildEnv(t, ks, requiredPlain()))
			t.Setenv("CRYPTO_KEYSET", value)
			_, _, err := loadCaptured(t)
			if err == nil || !strings.Contains(err.Error(), "security.keyset must not be ENC") {
				t.Fatalf("err = %v, want security.keyset must not be ENC", err)
			}
		})
	}
}

// [F34-37] 欄位互換：A 欄位的密文貼到 B 欄位 → 啟動失敗，只帶欄位路徑與原因類別.
func TestLoad_FieldSwapRejected(t *testing.T) {
	ks := newKeyset(t, 2)
	plains := requiredPlain()

	useProductionYAML(t)
	envs := buildEnv(t, ks, plains)
	swapped := encryptAs(t, ks, "LINE_CHANNEL_TOKEN", plains["LINE_CHANNEL_SECRET"])
	envs["LINE_CHANNEL_SECRET"] = swapped
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)

	_, _, err := loadCaptured(t)
	if err == nil {
		t.Fatal("swapped ciphertext must fail Load")
	}
	for _, want := range []string{"line.channel_secret", "authentication failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "no keyset") || strings.Contains(err.Error(), swapped) {
		t.Errorf("err = %v, must not say no keyset or echo the ciphertext", err)
	}

	// 正對照：為 line.channel_secret 加密的值 → 成功（證明上面的失敗來自 AAD，不是 keyset 或別的欄位）.
	envs["LINE_CHANNEL_SECRET"] = encryptAs(t, ks, "LINE_CHANNEL_SECRET", plains["LINE_CHANNEL_SECRET"])
	setEnv(t, envs)
	if _, _, err := loadCaptured(t); err != nil {
		t.Fatalf("control Load: %v", err)
	}
}

// [F34-38] 7 個必要欄位全 ENC（以 SecretFields 的路徑迴圈加密）、4 個 AI 金鑰空、強制模式開 → 成功、無 plaintext 字樣.
func TestLoad_Production_Enforce_AllENC_Passes(t *testing.T) {
	useProductionYAML(t)
	ks := newKeyset(t, 3)
	plains := requiredPlain()
	setEnv(t, buildEnv(t, ks, plains))
	t.Setenv("CRYPTO_KEYSET", ks)
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "true")

	c, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := map[string]string{
		"MONGO_URI":           c.Database.Mongo.URI,
		"REDIS_ADDR":          c.Database.Redis.Addr,
		"REDIS_PASSWORD":      c.Database.Redis.Password,
		"LINE_CHANNEL_SECRET": c.Line.ChannelSecret,
		"LINE_CHANNEL_TOKEN":  c.Line.ChannelToken,
		"CWA_AUTH_KEY":        c.Weather.CWAAuthKey,
		"ADMIN_TOKEN":         c.Security.AdminToken,
	}
	for env, want := range plains {
		if got[env] != want {
			t.Errorf("%s decrypted to a different value", env)
		}
	}
	if strings.Contains(logs, "plaintext") {
		t.Errorf("logs mention plaintext although every secret is ENC: %s", logs)
	}
}

// [F34-38] 警告模式：只列 env 名（依表序），不帶值、不帶路徑+值.
func TestLoad_Production_PlaintextWarnsNamesOnly(t *testing.T) {
	useProductionYAML(t)
	ks := newKeyset(t, 2)
	plains := requiredPlain()
	plains["GROQ_API_KEY"] = "SENTINEL-groq-key"
	setEnv(t, buildEnv(t, ks, plains, "GROQ_API_KEY", "LINE_CHANNEL_TOKEN"))
	t.Setenv("CRYPTO_KEYSET", ks)

	_, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if n := strings.Count(logs, msgPlaintext); n != 1 {
		t.Fatalf("plaintext warnings = %d, want 1; logs: %s", n, logs)
	}
	// 欄位順序依 SecretFields（1.3 表）：LINE_CHANNEL_TOKEN 在 GROQ_API_KEY 之前.
	if !strings.Contains(logs, "fields=LINE_CHANNEL_TOKEN,GROQ_API_KEY") {
		t.Errorf("fields list wrong; logs: %s", logs)
	}
	assertNoSecrets(t, logs, plains)
}

// [F34-38] keyset 空：一則 keyset 警告，且仍列出明文欄位名.
func TestLoad_Production_EmptyKeysetWarns(t *testing.T) {
	useProductionYAML(t)
	plains := requiredPlain()
	delete(plains, "REDIS_ADDR")
	delete(plains, "REDIS_PASSWORD")
	delete(plains, "CWA_AUTH_KEY")
	plains["GEMINI_API_KEY"] = "SENTINEL-gemini-key"
	setEnv(t, plains)

	_, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.Contains(logs, msgKeysetGone) {
		t.Errorf("missing keyset-empty warning; logs: %s", logs)
	}
	if strings.Count(logs, msgPlaintext) != 1 || !strings.Contains(logs, "fields=MONGO_URI,LINE_CHANNEL_SECRET,LINE_CHANNEL_TOKEN,GEMINI_API_KEY,ADMIN_TOKEN") {
		t.Errorf("plaintext field list missing or wrong; logs: %s", logs)
	}
	assertNoSecrets(t, logs, plains)
}

// [F34-38] 強制模式 + 有明文 → 啟動錯誤，只列 env 名.
func TestLoad_Production_Enforce_PlaintextFails(t *testing.T) {
	useProductionYAML(t)
	ks := newKeyset(t, 2)
	plains := requiredPlain()
	setEnv(t, buildEnv(t, ks, plains, "LINE_CHANNEL_TOKEN"))
	t.Setenv("CRYPTO_KEYSET", ks)
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "true")

	_, _, err := loadCaptured(t)
	if err == nil || !strings.Contains(err.Error(), "plaintext secrets: LINE_CHANNEL_TOKEN") {
		t.Fatalf("err = %v, want plaintext secrets: LINE_CHANNEL_TOKEN", err)
	}
	assertNoSecrets(t, err.Error(), plains)
}

// [F34-38] 強制模式 + keyset 空 → 啟動錯誤（只查明文不查 keyset 會在這列漏掉）.
func TestLoad_Production_Enforce_EmptyKeysetFails(t *testing.T) {
	useProductionYAML(t)
	plains := requiredPlain()
	setEnv(t, plains)
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "1")

	_, _, err := loadCaptured(t)
	if err == nil || !strings.Contains(err.Error(), "keyset is empty") {
		t.Fatalf("err = %v, want keyset is empty", err)
	}
	assertNoSecrets(t, err.Error(), plains)
}

// [F34-38] 開關解析與環境範圍：production 的 maybe 啟動失敗且不回顯值；非 production 完全不判不警告.
func TestLoad_Enforce_ParseAndEnvScope(t *testing.T) {
	t.Run("production invalid bool", func(t *testing.T) {
		useProductionYAML(t)
		setEnv(t, requiredPlain())
		t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "maybe")
		_, _, err := loadCaptured(t)
		if err == nil || !strings.Contains(err.Error(), "security.require_encrypted") || strings.Contains(err.Error(), "maybe") {
			t.Fatalf("err = %v, want security.require_encrypted without the raw value", err)
		}
	})

	t.Run("non-production ignores the switch", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o750); err != nil {
			t.Fatal(err)
		}
		yamlText := "database:\n  mongo:\n    uri: ${MONGO_URI}\nline:\n  channel_secret: ${LINE_CHANNEL_SECRET}\n" +
			"  channel_token: ${LINE_CHANNEL_TOKEN}\nsecurity:\n  keyset: ${CRYPTO_KEYSET}\n  require_encrypted: ${REQUIRE_ENCRYPTED_SECRETS}\n"
		if err := os.WriteFile(filepath.Join(dir, "configs", "testenv.yaml"), []byte(yamlText), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		t.Setenv("APP_ENV", "testenv")
		t.Setenv("MONGO_URI", "mongodb://plain-host")
		t.Setenv("LINE_CHANNEL_SECRET", "plain-secret")
		t.Setenv("LINE_CHANNEL_TOKEN", "plain-token")
		t.Setenv("CRYPTO_KEYSET", "")
		t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "true")
		_, logs, err := loadCaptured(t)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if strings.Contains(logs, "plaintext") || strings.Contains(logs, "keyset is empty") {
			t.Errorf("non-production must not warn about secrets; logs: %s", logs)
		}
	})
}

// [F34-37] 舊格式 ENC(<b64>) 仍可讀，但每欄一則 Warn 並提示 reencrypt.
func TestLoad_LegacyFormat_WarnsPerField(t *testing.T) {
	useProductionYAML(t)
	ks := newKeyset(t, 2)
	plains := requiredPlain()
	envs := buildEnv(t, ks, plains)
	for _, env := range []string{"REDIS_PASSWORD", "CWA_AUTH_KEY"} {
		ct, err := crypto.Encrypt(plains[env], ks)
		if err != nil {
			t.Fatalf("legacy Encrypt: %v", err)
		}
		envs[env] = "ENC(" + ct + ")"
	}
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)

	c, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if n := strings.Count(logs, msgLegacy); n != 2 {
		t.Fatalf("legacy warnings = %d, want 2 (one per field); logs: %s", n, logs)
	}
	for _, path := range []string{"database.redis.password", "weather.cwa_auth_key"} {
		if !strings.Contains(logs, "field="+path) {
			t.Errorf("missing legacy warning for %s", path)
		}
	}
	if c.Database.Redis.Password != plains["REDIS_PASSWORD"] {
		t.Error("legacy value was not decrypted")
	}
}

// 環境變數先展開、再解密：ENC 的 base64 含 + / = 也要原封不動.
func TestLoad_ENCInEnvExpandedThenDecrypted(t *testing.T) {
	ks := newKeyset(t, 2)
	var enc, plain string
	for i := range 2000 {
		plain = "SENTINEL-special-" + strings.Repeat("x", i%7)
		enc = encryptAs(t, ks, "MONGO_URI", plain)
		if strings.Contains(enc, "+") && strings.Contains(enc, "/") && strings.Contains(enc, "=") {
			break
		}
		enc = ""
	}
	if enc == "" {
		t.Fatal("could not generate an ENC value containing + / =")
	}
	useProductionYAML(t)
	plains := requiredPlain()
	envs := buildEnv(t, ks, plains)
	envs["MONGO_URI"] = enc
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)

	c, _, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Database.Mongo.URI != plain {
		t.Fatal("ENC value containing + / = was not decrypted correctly")
	}
}

// [F34-37] Render 貼值多了換行或空白:ENC 值仍要解開,不能原樣當明文用(MONGO_URI 會連不上、LINE secret 會讓 webhook 全部 401).
func TestLoad_ENCWithSurroundingWhitespaceIsDecrypted(t *testing.T) {
	ks := newKeyset(t, 2)
	const plain = "SENTINEL-mongo-with-whitespace"
	useProductionYAML(t)
	envs := buildEnv(t, ks, requiredPlain())
	envs["MONGO_URI"] = "\n " + encryptAs(t, ks, "MONGO_URI", plain) + "\n"
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)

	c, _, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Database.Mongo.URI != plain {
		t.Fatal("ENC value with surrounding whitespace was used verbatim instead of decrypted")
	}
}

// [F34-37] 把 encrypt 印出的整行 NAME=ENC(v1:…),或加了引號的值貼進 Render → 啟動失敗,不能被當明文秘密用;錯誤只帶路徑.
func TestLoad_ENCPastedWithNameOrQuotesRejected(t *testing.T) {
	ks := newKeyset(t, 2)
	const plain = "SENTINEL-mongo-pasted-line"
	enc := encryptAs(t, ks, "MONGO_URI", plain)
	for name, value := range map[string]string{
		"whole NAME=ENC line": "MONGO_URI=" + enc,
		"double-quoted ENC":   `"` + enc + `"`,
	} {
		t.Run(name, func(t *testing.T) {
			useProductionYAML(t)
			envs := buildEnv(t, ks, requiredPlain())
			envs["MONGO_URI"] = value
			setEnv(t, envs)
			t.Setenv("CRYPTO_KEYSET", ks)

			_, _, err := loadCaptured(t)
			if err == nil {
				t.Fatal("a value carrying ENC(v1: that is not a well-formed ENC value must fail Load")
			}
			msg := err.Error()
			if !strings.Contains(msg, pathOf(t, "MONGO_URI")) {
				t.Errorf("error must name the field path: %q", msg)
			}
			if strings.Contains(msg, enc) || strings.Contains(msg, plain) {
				t.Errorf("error must not carry the value: %q", msg)
			}
		})
	}
}

// [F34-37] 開頭是 ENC( 卻不成形(截斷、結尾多字)→ 啟動失敗,錯誤只帶欄位路徑,不帶值.
func TestLoad_MalformedENCRejectedWithoutValue(t *testing.T) {
	ks := newKeyset(t, 2)
	const plain = "SENTINEL-mongo-malformed"
	useProductionYAML(t)
	envs := buildEnv(t, ks, requiredPlain())
	enc := encryptAs(t, ks, "MONGO_URI", plain)
	envs["MONGO_URI"] = enc + "x"
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)

	_, _, err := loadCaptured(t)
	if err == nil {
		t.Fatal("malformed ENC value must fail Load")
	}
	msg := err.Error()
	if !strings.Contains(msg, pathOf(t, "MONGO_URI")) {
		t.Errorf("error must name the field path: %q", msg)
	}
	if strings.Contains(msg, enc) || strings.Contains(msg, plain) {
		t.Errorf("error must not carry the value: %q", msg)
	}
}

// [F34-38] 真實 production.yaml：標記欄位的值都是 ${<Env>}、Path 都解析得到可設定的 string 欄位；
// 看起來像機密的 ${...} 欄位都要有 secret 標記.
var secretish = regexp.MustCompile(`(?i)(secret|token|passw(or)?d|passphrase|credential|dsn|webhook|uri|addr|user_id|(^|_)keys?\d*(_|$))`)

func TestSecretish_Names(t *testing.T) {
	for name, want := range map[string]bool{
		"signing_key": true, "private_key": true, "sentry_dsn": true, "credential": true, "webhook_url": true, "gemini_api_key": true,
		"api_keys": true, "api_key_2": true, "auth_key_v2": true, "api_key_backup": true, "gemini_api_key2": true, "keyset": false,
		"trusted_proxies": false, "qa_daily": false, "nvidia_models": false,
	} {
		if got := secretish.MatchString(name); got != want {
			t.Errorf("secretish(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestSecretFields_MatchProductionYaml(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "production.yaml"))
	if err != nil {
		t.Fatalf("read production.yaml: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse production.yaml: %v", err)
	}
	inTable := map[string]bool{}
	for _, sf := range SecretFields {
		inTable[sf.Path] = true
		if got := yamlScalar(doc, sf.Path); got != "${"+sf.Env+"}" {
			t.Errorf("production.yaml %s = %q, want ${%s}", sf.Path, got, sf.Env)
		}
		if _, ok := stringFieldByPath(reflectConfig(), sf.Path); !ok {
			t.Errorf("path %s does not resolve to a settable string field", sf.Path)
		}
	}

	// [F1210-01] user_id 也算：使用者識別碼清單沒登記就加密不了，貼密文會讓部署起不來.
	for _, leaf := range yamlLeaves(doc, "") {
		name := leaf.path[strings.LastIndex(leaf.path, ".")+1:]
		if leaf.path == keysetPath || !strings.HasPrefix(leaf.value, "${") || !secretish.MatchString(name) {
			continue
		}
		if !inTable[leaf.path] {
			t.Errorf("%s (%s) looks like a secret: add a secret tag to its field", leaf.path, leaf.value)
		}
	}
}

// [F34-38] 帶全部 env 跑真實 production.yaml 的 Load；非機敏 AI 欄位即使填 ENC 也照解，不算明文、不報錯.
func TestLoad_ProductionYaml_Parses(t *testing.T) {
	useProductionYAML(t)
	ks := newKeyset(t, 2)
	plains := requiredPlain()
	envs := buildEnv(t, ks, plains)
	const models = "model-a,model-b"
	envs["NVIDIA_MODELS"] = func() string {
		enc, err := crypto.EncryptValue(models, ks, "ai.nvidia_models")
		if err != nil {
			t.Fatal(err)
		}
		return enc
	}()
	envs["GROQ_MODELS"] = "plain-model"
	envs["AI_ATTEMPT_TIMEOUT_SECONDS"] = "30"
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", ks)
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "true")

	c, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.AI.NVIDIAModels != models || c.AI.GroqModels != "plain-model" {
		t.Errorf("non-secret AI fields wrong: nvidia=%q groq=%q", c.AI.NVIDIAModels, c.AI.GroqModels)
	}
	if strings.Contains(logs, "plaintext") {
		t.Errorf("non-secret fields must not count as plaintext; logs: %s", logs)
	}
}

// [F34-39] 值仍在舊金鑰：一則 Warn，只列該 env 名.
func TestLoad_Production_NonPrimaryKeyWarns(t *testing.T) {
	useProductionYAML(t)
	k1 := newKeyset(t, 2)
	k2, err := crypto.RotateKeySet(k1)
	if err != nil {
		t.Fatal(err)
	}
	plains := requiredPlain()
	envs := buildEnv(t, k2, plains)
	for _, env := range []string{"REDIS_PASSWORD", "CWA_AUTH_KEY"} {
		envs[env] = encryptAs(t, k1, env, plains[env])
	}
	setEnv(t, envs)
	t.Setenv("CRYPTO_KEYSET", k2)

	_, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if n := strings.Count(logs, msgNotPrimary); n != 1 {
		t.Fatalf("not-on-primary warnings = %d, want 1; logs: %s", n, logs)
	}
	if !strings.Contains(logs, "fields=REDIS_PASSWORD,CWA_AUTH_KEY") {
		t.Errorf("fields list wrong; logs: %s", logs)
	}
	assertNoSecrets(t, logs, plains, k1, k2, envs["REDIS_PASSWORD"], envs["CWA_AUTH_KEY"])
}

// [F34-39] 正對照：全部已在主金鑰 → 無該 Warn.
func TestLoad_Production_PrimaryKeyNoWarn(t *testing.T) {
	useProductionYAML(t)
	k1 := newKeyset(t, 2)
	k2, err := crypto.RotateKeySet(k1)
	if err != nil {
		t.Fatal(err)
	}
	setEnv(t, buildEnv(t, k2, requiredPlain()))
	t.Setenv("CRYPTO_KEYSET", k2)

	_, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if strings.Contains(logs, msgNotPrimary) {
		t.Errorf("unexpected not-on-primary warning; logs: %s", logs)
	}
}

// [F34-39] 強制模式只管明文與空 keyset，不因舊金鑰失敗（輪替中途部署不能中斷）.
func TestLoad_Enforce_NonPrimaryStillStarts(t *testing.T) {
	useProductionYAML(t)
	k1 := newKeyset(t, 2)
	k2, err := crypto.RotateKeySet(k1)
	if err != nil {
		t.Fatal(err)
	}
	setEnv(t, buildEnv(t, k1, requiredPlain()))
	t.Setenv("CRYPTO_KEYSET", k2)
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "true")

	_, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load must succeed in enforce mode with old-key values: %v", err)
	}
	if !strings.Contains(logs, msgNotPrimary) {
		t.Errorf("expected the not-on-primary warning; logs: %s", logs)
	}
}

// [F34-36][F34-37] `KMS(` keyset 在警告與強制模式都啟動失敗，不得當空 keyset、不得先 Warn 再啟動.
func TestLoad_Production_KMSPrefixKeysetFailsClosed(t *testing.T) {
	const kmsValue = "KMS(SENTINEL-KS)"
	ks := newKeyset(t, 2)
	plains := requiredPlain()
	for _, require := range []string{"", "true"} {
		for _, mode := range []string{"plaintext fields", "ENC fields"} {
			t.Run("require="+require+"/"+mode, func(t *testing.T) {
				useProductionYAML(t)
				if mode == "ENC fields" {
					setEnv(t, buildEnv(t, ks, plains))
				} else {
					setEnv(t, plains)
				}
				t.Setenv("CRYPTO_KEYSET", kmsValue)
				t.Setenv("REQUIRE_ENCRYPTED_SECRETS", require)
				c, logs, err := loadCaptured(t)
				if err == nil || c != nil {
					t.Fatalf("Load must fail closed on a KMS( keyset (err=%v)", err)
				}
				for _, want := range []string{"security.keyset", "unsupported keyset source"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("err = %v, want it to contain %q", err, want)
					}
				}
				assertNoSecrets(t, err.Error()+logs, plains, "SENTINEL-KS")
				if strings.Contains(logs, "plaintext") {
					t.Errorf("must not warn and continue; logs: %s", logs)
				}
			})
		}
	}
}

// pinnedSecrets 是上線中密文所綁的 12 組 (環境變數名, yaml 路徑)；寫死字面值，不從 SecretFields 推導.
var pinnedSecrets = []struct{ env, path, plain string }{
	{"MONGO_URI", "database.mongo.uri", "mongodb://SENTINEL-mongo-host:27017/db"},
	{"REDIS_ADDR", "database.redis.addr", "SENTINEL-redis-host:6379"},
	{"REDIS_PASSWORD", "database.redis.password", "SENTINEL-redis-pw"},
	{"LINE_CHANNEL_SECRET", "line.channel_secret", "SENTINEL-line-secret"},
	{"LINE_CHANNEL_TOKEN", "line.channel_token", "SENTINEL-line-token"},
	{"CWA_AUTH_KEY", "weather.cwa_auth_key", "SENTINEL-cwa-key"},
	{"GEMINI_API_KEY", "ai.gemini_api_key", "SENTINEL-gemini-key"},
	{"GROQ_API_KEY", "ai.groq_api_key", "SENTINEL-groq-key"},
	{"NVIDIA_API_KEY", "ai.nvidia_api_key", "SENTINEL-nvidia-key"},
	{"ANTHROPIC_API_KEY", "ai.anthropic_api_key", "SENTINEL-anthropic-key"},
	{"ADMIN_TOKEN", "security.admin_token", "SENTINEL-admin-token-0123456789abcdef0123"},
	{"AI_LOOKUP_USER_IDS", "ai.lookup_user_ids", "SENTINEL-lookup-user"},
}

// pinnedEnv 以寫死的路徑把 12 個值都加密，plainEnv 指名的那一個保持明文.
func pinnedEnv(t *testing.T, ks, plainEnv string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range pinnedSecrets {
		if p.env == plainEnv {
			out[p.env] = p.plain
			continue
		}
		enc, err := crypto.EncryptValue(p.plain, ks, p.path)
		if err != nil {
			t.Fatalf("EncryptValue(%s): %v", p.env, err)
		}
		out[p.env] = enc
	}
	return out
}

// loadPinned 在強制模式下以 envs 啟動；呼叫前先 useProductionYAML（每個測試一次）.
func loadPinned(t *testing.T, ks string, envs map[string]string) (*Config, error) {
	t.Helper()
	for _, p := range pinnedSecrets {
		t.Setenv(p.env, envs[p.env])
	}
	t.Setenv("CRYPTO_KEYSET", ks)
	t.Setenv("REQUIRE_ENCRYPTED_SECRETS", "true")
	c, _, err := loadCaptured(t)
	return c, err
}

// [F1226-22] 現有 12 個密文不必重新加密：路徑不變、都還在必須加密清單、工具給的路徑相同.
func TestExistingSecretPathsUnchanged(t *testing.T) {
	ks := newKeyset(t, 2)
	encryptable, _, err := EncryptableFields(readProductionYAML(t))
	if err != nil {
		t.Fatalf("EncryptableFields: %v", err)
	}
	for _, p := range pinnedSecrets {
		want := SecretField{Env: p.env, Path: p.path}
		if !slices.Contains(SecretFields, want) {
			t.Errorf("SecretFields is missing %v", want)
		}
		if !slices.Contains(encryptable, want) {
			t.Errorf("EncryptableFields is missing %v", want)
		}
	}

	useProductionYAML(t)
	c, err := loadPinned(t, ks, pinnedEnv(t, ks, ""))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, p := range pinnedSecrets {
		field, ok := stringFieldByPath(reflect.ValueOf(c).Elem(), p.path)
		if !ok || field.String() != p.plain {
			t.Errorf("%s did not decrypt back", p.env)
		}
	}

	envs := pinnedEnv(t, ks, "")
	envs["MONGO_URI"] = envs["REDIS_ADDR"]
	if _, err := loadPinned(t, ks, envs); err == nil || !strings.Contains(err.Error(), "authentication failed") {
		t.Errorf("ciphertext of another path: err = %v, want authentication failed", err)
	}
}

// [F1226-22] 強制模式下 12 個參數任一個填明文都擋啟動.
func TestEnforceMode_EveryPinnedSecretRejectsPlaintext(t *testing.T) {
	ks := newKeyset(t, 2)
	useProductionYAML(t)
	if _, err := loadPinned(t, ks, pinnedEnv(t, ks, "")); err != nil {
		t.Fatalf("all encrypted: Load: %v", err)
	}
	for _, p := range pinnedSecrets {
		t.Run(p.env, func(t *testing.T) {
			_, err := loadPinned(t, ks, pinnedEnv(t, ks, p.env))
			if err == nil || !strings.HasSuffix(err.Error(), "plaintext secrets: "+p.env) {
				t.Fatalf("err = %v, want plaintext secrets: %s", err, p.env)
			}
		})
	}
}

// [F1226-24] 沒標記的參數由舊金鑰加密時啟動會提醒：清單內列名字、其餘列 yaml 路徑，不帶值.
func TestLoad_UnlistedOnOldKeyWarns(t *testing.T) {
	k1 := newKeyset(t, 2)
	k2, err := crypto.RotateKeySet(k1)
	if err != nil {
		t.Fatal(err)
	}
	unlisted := []struct{ env, path, plain string }{
		{"TRUSTED_PROXIES", "server.trusted_proxies", "SENTINEL-proxies"},
		{"LIFF_ID", "liff.id", "SENTINEL-liff-id"},
	}
	tests := []struct {
		name, ks, want string
	}{
		{"old key", k1, `fields=REDIS_PASSWORD,liff.id,server.trusted_proxies`},
		{"primary key", k2, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			useProductionYAML(t)
			plains := requiredPlain()
			envs := buildEnv(t, k2, plains)
			envs["REDIS_PASSWORD"] = encryptAs(t, tc.ks, "REDIS_PASSWORD", plains["REDIS_PASSWORD"])
			for _, u := range unlisted {
				enc, encErr := crypto.EncryptValue(u.plain, tc.ks, u.path)
				if encErr != nil {
					t.Fatalf("EncryptValue(%s): %v", u.env, encErr)
				}
				envs[u.env] = enc
			}
			setEnv(t, envs)
			t.Setenv("CRYPTO_KEYSET", k2)

			_, logs, loadErr := loadCaptured(t)
			if loadErr != nil {
				t.Fatalf("Load: %v", loadErr)
			}
			warned := 0
			if tc.want != "" {
				warned = 1
				if !strings.Contains(logs, tc.want) {
					t.Errorf("want %q in logs: %s", tc.want, logs)
				}
			}
			if n := strings.Count(logs, msgNotPrimary); n != warned {
				t.Errorf("not-on-primary warnings = %d, want %d; logs: %s", n, warned, logs)
			}
			assertNoSecrets(t, logs, plains, "SENTINEL-proxies", "SENTINEL-liff-id", envs["TRUSTED_PROXIES"])
		})
	}
}

func reflectConfig() reflect.Value { return reflect.ValueOf(&Config{}).Elem() }

// yamlScalar 取 yaml 文件裡某個點分路徑的字串值（找不到回空字串）.
func yamlScalar(doc map[string]any, path string) string {
	var cur any = doc
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[part]
	}
	s, _ := cur.(string)
	return s
}

type yamlLeaf struct{ path, value string }

// yamlLeaves 列出所有字串葉節點（點分路徑 → 值）.
func yamlLeaves(node any, prefix string) []yamlLeaf {
	switch n := node.(type) {
	case map[string]any:
		var out []yamlLeaf
		for k, v := range n {
			child := k
			if prefix != "" {
				child = prefix + "." + k
			}
			out = append(out, yamlLeaves(v, child)...)
		}
		return out
	case string:
		return []yamlLeaf{{path: prefix, value: n}}
	}
	return nil
}

// [F34-37] 路徑名稱解析與 yaml.v3 一致：tag 逗號前、無 tag 用小寫欄位名、"-" 與未匯出欄位略過.
func TestYamlName(t *testing.T) {
	type sample struct {
		Tagged   string `yaml:"tagged_name"`
		WithOpts string `yaml:"opt_name,omitempty"`
		Skipped  string `yaml:"-"`
		Untagged string
		hidden   string
	}
	typ := reflect.TypeOf(sample{hidden: "x"})
	want := map[string]string{"Tagged": "tagged_name", "WithOpts": "opt_name", "Skipped": "", "Untagged": "untagged", "hidden": ""}
	for fieldName, expected := range want {
		field, ok := typ.FieldByName(fieldName)
		if !ok {
			t.Fatalf("sample has no field %s", fieldName)
		}
		if got := yamlName(&field); got != expected {
			t.Errorf("yamlName(%s) = %q, want %q", fieldName, got, expected)
		}
	}
}

// [F34-37][F34-38] 只有空白的 keyset 與空字串同樣視為「沒設」：警告模式照常啟動並警告，不是 keyset 無效而啟動失敗.
func TestLoad_Production_WhitespaceKeysetIsEmpty(t *testing.T) {
	useProductionYAML(t)
	plains := requiredPlain()
	setEnv(t, plains)
	t.Setenv("CRYPTO_KEYSET", "  \t ")

	_, logs, err := loadCaptured(t)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.Contains(logs, msgKeysetGone) {
		t.Errorf("missing keyset-empty warning; logs: %s", logs)
	}
}
