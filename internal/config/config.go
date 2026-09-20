package config

import (
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

const (
	minJWTSecretLength     = 16
	minJWTSecretProduction = 32
	envDevelopment         = "development"
	envProduction          = "production"
	maxPasswordResetTTL    = 24 * time.Hour
	minCardTokenSecret     = 32
)

var cardCurrencies = map[string]bool{"RUB": true, "USD": true, "EUR": true, "GBP": true}
var telegramBotTokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{30,}$`)

type loadError struct {
	problems []string
}

func (e *loadError) Error() string {
	return "config:\n  - " + strings.Join(e.problems, "\n  - ")
}

func (e *loadError) add(format string, args ...any) {
	e.problems = append(e.problems, fmt.Sprintf(format, args...))
}

type HTTP struct {
	Addr           string
	ReadTimeout    time.Duration
	WriteTimeout   time.Duration
	IdleTimeout    time.Duration
	RequestTimeout time.Duration
	MaxBodyBytes   int64
	AllowedOrigins []string
	RateLimit      bool
	TrustProxy     bool
	TrustedProxies []string
	ExposeDocs     bool
}

type Mongo struct {
	URI            string
	Database       string
	Timeout        time.Duration
	MaxPoolSize    uint64
	MinPoolSize    uint64
	MaxConnIdleTTL time.Duration
}

type JWT struct {
	Secret         string
	AccessTokenTTL time.Duration
	RefreshTTL     time.Duration
}

type Remnawave struct {
	URL     string
	Token   string
	Squad   string
	Timeout time.Duration
	Retries int
}

func (r Remnawave) Enabled() bool { return r.URL != "" }

type Billing struct {
	Interval time.Duration
	Trial    time.Duration
}

type NowPayments struct {
	URL          string
	APIKey       string
	IPNSecret    string
	Timeout      time.Duration
	Retries      int
	PollInterval time.Duration
}

func (n NowPayments) Enabled() bool { return n.APIKey != "" && n.IPNSecret != "" }

type CloudPayments struct {
	URL          string
	PublicID     string
	Secret       string
	TokenSecret  string
	Currency     string
	VerifyCents  int
	Timeout      time.Duration
	Retries      int
	PollInterval time.Duration
}

func (c CloudPayments) Enabled() bool {
	return c.PublicID != "" && c.Secret != "" && c.TokenSecret != ""
}

type Workers struct {
	SyncInterval   time.Duration
	UsageInterval  time.Duration
	UsageTTL       time.Duration
	HealthInterval time.Duration
	ProbeTTL       time.Duration
}

type Email struct {
	APIKey        string
	From          string
	FromName      string
	Timeout       time.Duration
	MaxConcurrent int
}

func (e Email) Enabled() bool { return e.APIKey != "" }

type Telegram struct {
	BotToken          string
	AdminIDs          []int64
	LeadNotifications bool
}

func (t Telegram) Enabled() bool { return t.BotToken != "" && len(t.AdminIDs) > 0 }

type Config struct {
	Telegram         Telegram
	Env              string
	HTTP             HTTP
	Billing          Billing
	NowPayments      NowPayments
	CloudPayments    CloudPayments
	Mongo            Mongo
	JWT              JWT
	Email            Email
	Remnawave        Remnawave
	Workers          Workers
	PublicURL        string
	FrontendURL      string
	SupportEmail     string
	PlanRequestTo    []string
	VerificationTTL  time.Duration
	InviteTTL        time.Duration
	PasswordResetTTL time.Duration
	SubscriptionURL  string
	ResendCooldown   time.Duration
	ActivityTTL      time.Duration
	ProbeToken       string
}

func (c *Config) IsProduction() bool { return c.Env == envProduction }

func Load() (*Config, error) {
	_ = godotenv.Load()

	fail := &loadError{}
	requestTimeout := envDuration("HTTP_REQUEST_TIMEOUT", 20*time.Second, fail)
	appEnv := env("APP_ENV", envDevelopment)
	if appEnv != envDevelopment && appEnv != envProduction {
		fail.add("APP_ENV must be %q or %q, got %q", envDevelopment, envProduction, appEnv)
	}
	production := appEnv == envProduction

	cfg := &Config{
		Env: appEnv,
		Telegram: Telegram{
			BotToken:          env("TELEGRAM_BOT_TOKEN", ""),
			AdminIDs:          telegramAdminIDs(envList("TELEGRAM_ADMIN_IDS", nil), fail),
			LeadNotifications: envBool("TELEGRAM_LEAD_NOTIFICATIONS", false, fail),
		},
		HTTP: HTTP{
			Addr:           env("HTTP_ADDR", ":8080"),
			ReadTimeout:    envDuration("HTTP_READ_TIMEOUT", 10*time.Second, fail),
			WriteTimeout:   envDuration("HTTP_WRITE_TIMEOUT", requestTimeout+10*time.Second, fail),
			IdleTimeout:    envDuration("HTTP_IDLE_TIMEOUT", 60*time.Second, fail),
			RequestTimeout: requestTimeout,
			MaxBodyBytes:   int64(envInt("HTTP_MAX_BODY_BYTES", 1<<20, fail)),
			AllowedOrigins: envList("CORS_ALLOWED_ORIGINS", nil),
			RateLimit:      envBool("RATE_LIMIT_ENABLED", true, fail),
			TrustProxy:     envBool("TRUST_PROXY", false, fail),
			TrustedProxies: envPrefixes("TRUSTED_PROXIES", privateNetworks, fail),
			ExposeDocs:     envBool("EXPOSE_DOCS", !production, fail),
		},
		Mongo: Mongo{
			URI:            env("MONGO_URI", "mongodb://localhost:27017"),
			Database:       env("MONGO_DB", "vpn"),
			Timeout:        envDuration("MONGO_TIMEOUT", 10*time.Second, fail),
			MaxPoolSize:    uint64(envInt("MONGO_MAX_POOL_SIZE", 100, fail)),
			MinPoolSize:    uint64(envInt("MONGO_MIN_POOL_SIZE", 5, fail)),
			MaxConnIdleTTL: envDuration("MONGO_MAX_CONN_IDLE", 5*time.Minute, fail),
		},
		JWT: JWT{
			Secret:         env("JWT_SECRET", ""),
			AccessTokenTTL: envDuration("ACCESS_TOKEN_TTL", 15*time.Minute, fail),
			RefreshTTL:     envDuration("REFRESH_TOKEN_TTL", 30*24*time.Hour, fail),
		},
		Remnawave: Remnawave{
			URL:     strings.TrimRight(env("REMNAWAVE_URL", ""), "/"),
			Token:   env("REMNAWAVE_TOKEN", ""),
			Squad:   env("REMNAWAVE_SQUAD", ""),
			Timeout: envDuration("REMNAWAVE_TIMEOUT", 15*time.Second, fail),
			Retries: envInt("REMNAWAVE_RETRIES", 3, fail),
		},
		Workers: Workers{
			SyncInterval:   envDuration("SYNC_INTERVAL", 30*time.Second, fail),
			UsageInterval:  envDuration("USAGE_INTERVAL", 10*time.Minute, fail),
			UsageTTL:       envDuration("USAGE_SAMPLE_TTL", 2*365*24*time.Hour, fail),
			HealthInterval: envDuration("HEALTH_INTERVAL", time.Minute, fail),
			ProbeTTL:       envDuration("PROBE_TTL", 5*time.Minute, fail),
		},
		Email: Email{
			APIKey:        env("RESEND_API_KEY", ""),
			From:          env("EMAIL_FROM", ""),
			FromName:      env("EMAIL_FROM_NAME", "VPN"),
			Timeout:       envDuration("EMAIL_TIMEOUT", 15*time.Second, fail),
			MaxConcurrent: envInt("EMAIL_MAX_CONCURRENT", 4, fail),
		},
		PublicURL:        strings.TrimRight(env("APP_PUBLIC_URL", "http://localhost:8080"), "/"),
		FrontendURL:      strings.TrimRight(env("FRONTEND_URL", "http://localhost:3000"), "/"),
		SupportEmail:     normalizeEmail(env("SUPPORT_EMAIL", "")),
		PlanRequestTo:    envEmails("PLAN_REQUEST_EMAILS", fail),
		VerificationTTL:  envDuration("VERIFICATION_TTL", 2*time.Minute, fail),
		InviteTTL:        envDuration("INVITE_TTL", 72*time.Hour, fail),
		PasswordResetTTL: envDuration("PASSWORD_RESET_TTL", 30*time.Minute, fail),
		SubscriptionURL:  strings.TrimRight(env("SUBSCRIPTION_PUBLIC_URL", ""), "/"),
		ResendCooldown:   envDuration("VERIFICATION_RESEND_COOLDOWN", 2*time.Minute, fail),
		ActivityTTL:      envDuration("ACTIVITY_TTL", 180*24*time.Hour, fail),
		ProbeToken:       strings.TrimSpace(env("PROBE_TOKEN", "")),
		Billing: Billing{
			Interval: envDuration("BILLING_INTERVAL", time.Hour, fail),
			Trial:    envDuration("TRIAL_PERIOD", 72*time.Hour, fail),
		},
		NowPayments: NowPayments{
			URL:          strings.TrimRight(env("NOWPAYMENTS_URL", "https://api.nowpayments.io/v1"), "/"),
			APIKey:       env("NOWPAYMENTS_API_KEY", ""),
			IPNSecret:    env("NOWPAYMENTS_IPN_SECRET", ""),
			Timeout:      envDuration("NOWPAYMENTS_TIMEOUT", 20*time.Second, fail),
			Retries:      envInt("NOWPAYMENTS_RETRIES", 3, fail),
			PollInterval: envDuration("NOWPAYMENTS_POLL_INTERVAL", time.Minute, fail),
		},
		CloudPayments: CloudPayments{
			URL:          strings.TrimRight(env("CLOUDPAYMENTS_URL", "https://api.cloudpayments.ru"), "/"),
			PublicID:     env("CLOUDPAYMENTS_PUBLIC_ID", ""),
			Secret:       env("CLOUDPAYMENTS_API_SECRET", ""),
			TokenSecret:  env("CARD_TOKEN_SECRET", ""),
			Currency:     strings.ToUpper(env("CLOUDPAYMENTS_CURRENCY", "RUB")),
			VerifyCents:  envInt("CLOUDPAYMENTS_VERIFY_CENTS", 100, fail),
			Timeout:      envDuration("CLOUDPAYMENTS_TIMEOUT", 30*time.Second, fail),
			Retries:      envInt("CLOUDPAYMENTS_RETRIES", 3, fail),
			PollInterval: envDuration("CLOUDPAYMENTS_POLL_INTERVAL", time.Minute, fail),
		},
	}

	if cfg.SubscriptionURL == "" {
		cfg.SubscriptionURL = cfg.PublicURL
	}

	if cfg.SupportEmail == "" {
		cfg.SupportEmail = normalizeEmail(cfg.Email.From)
	}

	cfg.validate(fail)
	if len(fail.problems) > 0 {
		return nil, fail
	}
	return cfg, nil
}

func (c *Config) validate(fail *loadError) {
	minSecret := minJWTSecretLength
	if c.IsProduction() {
		minSecret = minJWTSecretProduction
	}

	switch {
	case c.JWT.Secret == "":
		fail.add("JWT_SECRET is required")
	case len(c.JWT.Secret) < minSecret:
		fail.add("JWT_SECRET must be at least %d characters (APP_ENV=%s)", minSecret, c.Env)
	}

	if c.JWT.RefreshTTL <= c.JWT.AccessTokenTTL {
		fail.add("REFRESH_TOKEN_TTL must be longer than ACCESS_TOKEN_TTL")
	}
	if c.PasswordResetTTL > maxPasswordResetTTL {
		fail.add("PASSWORD_RESET_TTL must be at most %s: a reset link is a password, "+
			"it must not outlive the person's attention", maxPasswordResetTTL)
	}
	if c.Mongo.URI == "" || c.Mongo.Database == "" {
		fail.add("MONGO_URI and MONGO_DB are required")
	}
	if c.PublicURL == "" {
		fail.add("APP_PUBLIC_URL is required")
	}
	if err := validateURL(c.PublicURL, "APP_PUBLIC_URL"); err != nil {
		fail.add("%s", err)
	}
	if err := validateURL(c.FrontendURL, "FRONTEND_URL"); err != nil {
		fail.add("%s", err)
	}
	if err := validateURL(c.SubscriptionURL, "SUBSCRIPTION_PUBLIC_URL"); err != nil {
		fail.add("%s", err)
	}

	if c.Remnawave.URL != "" && c.Remnawave.Token == "" {
		fail.add("REMNAWAVE_TOKEN is required when REMNAWAVE_URL is set")
	}
	if c.Remnawave.URL == "" && c.Remnawave.Token != "" {
		fail.add("REMNAWAVE_URL is required when REMNAWAVE_TOKEN is set")
	}
	if c.Remnawave.URL != "" && c.Remnawave.Squad == "" {
		fail.add("REMNAWAVE_SQUAD is required when REMNAWAVE_URL is set: " +
			"name or uuid of the internal squad every user is put into")
	}
	if c.Remnawave.URL != "" {
		if err := validateURL(c.Remnawave.URL, "REMNAWAVE_URL"); err != nil {
			fail.add("%s", err)
		}
	}

	c.validateTelegram(fail)
	c.validateNowPayments(fail)
	c.validateCloudPayments(fail)

	if len(c.HTTP.AllowedOrigins) == 0 {
		if c.IsProduction() {
			fail.add("CORS_ALLOWED_ORIGINS is required in production (list of origins or * to allow any)")
		} else {
			c.HTTP.AllowedOrigins = []string{"*"}
		}
	}
	if c.IsProduction() && !c.HTTP.RateLimit {
		fail.add("RATE_LIMIT_ENABLED must not be disabled in production")
	}

	if c.Email.APIKey != "" {
		if c.Email.From == "" {
			fail.add("EMAIL_FROM is required when RESEND_API_KEY is set")
		} else if _, err := mail.ParseAddress(c.Email.From); err != nil {
			fail.add("EMAIL_FROM must be an email address, got %q", c.Email.From)
		}
	}
}

func (c *Config) validateNowPayments(fail *loadError) {
	np := c.NowPayments

	if np.APIKey != "" && np.IPNSecret == "" {
		fail.add("NOWPAYMENTS_IPN_SECRET is required when NOWPAYMENTS_API_KEY is set: " +
			"without it callbacks cannot be verified and payments would be forgeable")
	}
	if np.IPNSecret != "" && np.APIKey == "" {
		fail.add("NOWPAYMENTS_API_KEY is required when NOWPAYMENTS_IPN_SECRET is set")
	}
	if err := validateURL(np.URL, "NOWPAYMENTS_URL"); err != nil {
		fail.add("%s", err)
	}
	if np.Enabled() && np.URL == "" {
		fail.add("NOWPAYMENTS_URL must not be empty when crypto payments are enabled")
	}
	if np.Enabled() && c.IsProduction() && !strings.HasPrefix(c.PublicURL, "https://") {
		fail.add("APP_PUBLIC_URL must be https in production: it is the address "+
			"NOWPayments posts payment callbacks to, got %q", c.PublicURL)
	}
}

func (c *Config) validateCloudPayments(fail *loadError) {
	cp := c.CloudPayments

	named := cp.PublicID != "" || cp.Secret != "" || cp.TokenSecret != ""
	switch {
	case named && cp.PublicID == "":
		fail.add("CLOUDPAYMENTS_PUBLIC_ID is required when card payments are set up")
	case named && cp.Secret == "":
		fail.add("CLOUDPAYMENTS_API_SECRET is required when card payments are set up: " +
			"without it notifications cannot be verified and a payment would be forgeable")
	case named && cp.TokenSecret == "":
		fail.add("CARD_TOKEN_SECRET is required when card payments are set up: " +
			"saved card tokens are encrypted with it")
	}
	if cp.TokenSecret != "" && len(cp.TokenSecret) < minCardTokenSecret {
		fail.add("CARD_TOKEN_SECRET must be at least %d characters", minCardTokenSecret)
	}
	if err := validateURL(cp.URL, "CLOUDPAYMENTS_URL"); err != nil {
		fail.add("%s", err)
	}
	if cp.Enabled() && cp.URL == "" {
		fail.add("CLOUDPAYMENTS_URL must not be empty when card payments are enabled")
	}
	if cp.Enabled() && !cardCurrencies[cp.Currency] {
		fail.add("CLOUDPAYMENTS_CURRENCY must be one of RUB, USD, EUR, GBP, got %q", cp.Currency)
	}
	if cp.Enabled() && c.IsProduction() && !strings.HasPrefix(c.PublicURL, "https://") {
		fail.add("APP_PUBLIC_URL must be https in production: it is the address "+
			"a payer returns to after 3-D Secure, got %q", c.PublicURL)
	}
}

func validateURL(raw, key string) error {
	if raw == "" {
		return nil
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("%s must be an absolute http(s) url, got %q", key, raw)
	}
	return nil
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envList(key string, def []string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}

	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return def
	}
	return out
}

var privateNetworks = []string{
	"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
	"169.254.0.0/16", "::1/128", "fc00::/7", "fe80::/10",
}

func envEmails(key string, fail *loadError) []string {
	values := envList(key, nil)

	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, err := mail.ParseAddress(value); err != nil {
			fail.add("%s: %q is not an email address", key, value)
			return nil
		}
		normalized := normalizeEmail(value)
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, value)
	}
	return out
}

func envPrefixes(key string, def []string, fail *loadError) []string {
	values := envList(key, def)

	for _, value := range values {
		if _, err := netip.ParsePrefix(value); err != nil {
			fail.add("%s: %q is not a network in CIDR form, for example 10.0.0.0/8", key, value)
			return def
		}
	}
	return values
}

func envInt(key string, def int, fail *loadError) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}

	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		fail.add("%s must be a positive integer, got %q", key, raw)
		return def
	}
	return v
}

func envBool(key string, def bool, fail *loadError) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}

	v, err := strconv.ParseBool(raw)
	if err != nil {
		fail.add("%s must be true or false, got %q", key, raw)
		return def
	}
	return v
}

func envDuration(key string, def time.Duration, fail *loadError) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}

	fail.add("%s must be a duration like 15m or a number of seconds, got %q", key, raw)
	return def
}

func normalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func telegramAdminIDs(values []string, fail *loadError) []int64 {
	ids := make([]int64, 0, len(values))
	seen := map[int64]bool{}
	for _, value := range values {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil || id <= 0 || id > 1<<52 {
			fail.add("TELEGRAM_ADMIN_IDS must contain positive numeric Telegram user IDs")
			continue
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if len(ids) > 20 {
		fail.add("TELEGRAM_ADMIN_IDS supports at most 20 administrators")
	}
	return ids
}

func (c *Config) validateTelegram(fail *loadError) {
	t := c.Telegram
	if t.BotToken != "" && !telegramBotTokenPattern.MatchString(t.BotToken) {
		fail.add("TELEGRAM_BOT_TOKEN has an invalid format")
	}
	if (t.BotToken != "" || len(t.AdminIDs) > 0 || t.LeadNotifications) && !t.Enabled() {
		fail.add("TELEGRAM_BOT_TOKEN and TELEGRAM_ADMIN_IDS must be configured together")
	}
	if t.Enabled() && c.IsProduction() {
		if !strings.HasPrefix(c.PublicURL, "https://") {
			fail.add("APP_PUBLIC_URL must be https for Telegram admin APIs in production")
		}
		for _, origin := range c.HTTP.AllowedOrigins {
			if strings.Contains(origin, "*") {
				fail.add("CORS_ALLOWED_ORIGINS must use explicit origins for Telegram admin APIs")
			}
		}
	}
}
