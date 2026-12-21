package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigDefaultDatabaseURLPrefersBackendDataFromRepoRoot(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "backend", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "data", "model-catalog.yaml"), []byte("version: 1\nmodels:\n  - name: test-model\n    category: test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withWorkingDir(t, tmp)
	t.Setenv("TOKENHUB_DATABASE_URL", "")
	t.Setenv("TOKENHUB_SQLITE_BACKUP_DIR", "")
	t.Setenv("TOKENHUB_MODEL_CATALOG_FILE", "")

	config := ConfigFromEnv()
	if config.DatabaseURL != "sqlite://backend/data/tokenhub.db" {
		t.Fatalf("expected backend data database, got %q", config.DatabaseURL)
	}
	if config.SQLiteBackupDir != "backend/data/backups" {
		t.Fatalf("expected backend data backup dir, got %q", config.SQLiteBackupDir)
	}
	if config.ModelCatalogFile != "data/model-catalog.yaml" {
		t.Fatalf("expected root model catalog, got %q", config.ModelCatalogFile)
	}
}

func TestConfigDefaultDatabaseURLUsesLocalDataFromBackendDir(t *testing.T) {
	tmp := t.TempDir()
	backendDir := filepath.Join(tmp, "backend")
	if err := os.MkdirAll(filepath.Join(backendDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "data", "model-catalog.yaml"), []byte("version: 1\nmodels:\n  - name: test-model\n    category: test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withWorkingDir(t, backendDir)
	t.Setenv("TOKENHUB_DATABASE_URL", "")
	t.Setenv("TOKENHUB_SQLITE_BACKUP_DIR", "")
	t.Setenv("TOKENHUB_MODEL_CATALOG_FILE", "")

	config := ConfigFromEnv()
	if config.DatabaseURL != defaultSQLiteDatabaseURL {
		t.Fatalf("expected local backend database, got %q", config.DatabaseURL)
	}
	if config.SQLiteBackupDir != "data/backups" {
		t.Fatalf("expected local backup dir, got %q", config.SQLiteBackupDir)
	}
	if config.ModelCatalogFile != "../data/model-catalog.yaml" {
		t.Fatalf("expected parent model catalog, got %q", config.ModelCatalogFile)
	}
}

func TestConfigDefaultPluginDirUsesBackendDataFromRepoRoot(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "backend", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	withWorkingDir(t, tmp)
	t.Setenv("TOKENHUB_PLUGIN_DIR", "")
	t.Setenv("TOKENHUB_DEPLOYMENT_TYPE", "")

	config := ConfigFromEnv()
	if config.PluginDir != "backend/data/plugins" {
		t.Fatalf("expected backend data plugin dir, got %q", config.PluginDir)
	}
}

func TestConfigParsesPluginDir(t *testing.T) {
	t.Setenv("TOKENHUB_PLUGIN_DIR", "/srv/tokenhub/plugins")

	config := ConfigFromEnv()
	if config.PluginDir != "/srv/tokenhub/plugins" {
		t.Fatalf("unexpected plugin dir: %q", config.PluginDir)
	}
}

func TestConfigDefaultPluginDirUsesContainerRuntimePath(t *testing.T) {
	t.Setenv("TOKENHUB_PLUGIN_DIR", "")
	t.Setenv("TOKENHUB_DEPLOYMENT_TYPE", containerDeploymentType)

	config := ConfigFromEnv()
	if config.PluginDir != "/app/plugins" {
		t.Fatalf("expected container plugin dir, got %q", config.PluginDir)
	}
}

func TestDefaultPluginDirUsesNativeInstallRoot(t *testing.T) {
	got := DefaultPluginDir(nativeDeploymentType, "/srv/tokenhub")
	if got != "/srv/tokenhub/plugins" {
		t.Fatalf("expected native plugin dir under install root, got %q", got)
	}
}

func TestConfigParsesTrustedProxyCIDRs(t *testing.T) {
	t.Setenv("TOKENHUB_TRUSTED_PROXY_CIDRS", "127.0.0.1, 10.0.0.0/8;2001:db8::/32")

	config := ConfigFromEnv()
	if len(config.TrustedProxyCIDRs) != 3 {
		t.Fatalf("expected three trusted proxy entries, got %#v", config.TrustedProxyCIDRs)
	}
}

func TestConfigParsesClusterCoordinationSettings(t *testing.T) {
	t.Setenv("TOKENHUB_CORS_ALLOWED_ORIGINS", "https://console.example.com,https://admin.example.com")
	t.Setenv("TOKENHUB_IN_FLIGHT_LEASE_TTL_SECONDS", "45")
	t.Setenv("TOKENHUB_CLUSTER_LOCK_TTL_SECONDS", "60")
	t.Setenv("TOKENHUB_BILLING_REDIS_URL", "redis://redis.example.test:6379/2")
	t.Setenv("TOKENHUB_GRACEFUL_SHUTDOWN_SECONDS", "90")

	config := ConfigFromEnv()
	if len(config.CORSAllowedOrigins) != 2 {
		t.Fatalf("expected two CORS origins, got %#v", config.CORSAllowedOrigins)
	}
	if config.InFlightLeaseTTLSeconds != 45 || config.ClusterLockTTLSeconds != 60 || config.GracefulShutdownSeconds != 90 {
		t.Fatalf("unexpected cluster settings: %+v", config)
	}
	if config.BillingRedisURL != "redis://redis.example.test:6379/2" {
		t.Fatalf("unexpected Redis billing URL: %+v", config)
	}
}

func TestConfigParsesImageExecutionSettings(t *testing.T) {
	t.Setenv("TOKENHUB_IMAGE_JOB_TIMEOUT_SECONDS", "300")
	t.Setenv("TOKENHUB_IMAGE_CAPABILITY_RETRY_SECONDS", "86400")

	config := ConfigFromEnv()
	if config.ImageJobTimeoutSeconds != 300 || config.ImageCapabilityRetrySecs != 86400 {
		t.Fatalf("unexpected image execution settings: %+v", config)
	}
}

func TestConfigFromEnvEnablesResponseWorkerStartup(t *testing.T) {
	config := ConfigFromEnv()
	if !config.ResponseWorkerStartupEnabled {
		t.Fatal("environment config must enable response worker startup polling")
	}
}

// TestConfigFromEnvPreservesProviderCatalogDisableValues covers the two opt-outs the
// deployment documentation offers for air-gapped installs: an empty upstream URL serves
// only the bundled catalog, and a zero interval stops the daily scheduler. Both are
// explicit values, so they must survive ConfigFromEnv instead of being replaced by the
// public URL and the 86400-second default.
func TestConfigFromEnvPreservesProviderCatalogDisableValues(t *testing.T) {
	t.Setenv("TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL", "")
	t.Setenv("TOKENHUB_PROVIDER_CATALOG_SYNC_INTERVAL_SECONDS", "0")

	config := ConfigFromEnv()
	if config.ProviderCatalogUpstreamURL != "" {
		t.Fatalf("empty upstream URL became %q, want the documented disabled value", config.ProviderCatalogUpstreamURL)
	}
	if config.ProviderCatalogSyncIntervalSeconds != 0 {
		t.Fatalf("zero interval became %d, want the documented disabled value", config.ProviderCatalogSyncIntervalSeconds)
	}
}

// TestConfigFromEnvDefaultsProviderCatalogWhenUnset keeps the other half of the
// contract: an operator who never sets the variables still gets the public upstream and
// the daily interval.
func TestConfigFromEnvDefaultsProviderCatalogWhenUnset(t *testing.T) {
	previousURL, hadURL := os.LookupEnv("TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL")
	previousInterval, hadInterval := os.LookupEnv("TOKENHUB_PROVIDER_CATALOG_SYNC_INTERVAL_SECONDS")
	if err := os.Unsetenv("TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL"); err != nil {
		t.Fatalf("unset upstream URL: %v", err)
	}
	if err := os.Unsetenv("TOKENHUB_PROVIDER_CATALOG_SYNC_INTERVAL_SECONDS"); err != nil {
		t.Fatalf("unset sync interval: %v", err)
	}
	t.Cleanup(func() {
		if hadURL {
			if err := os.Setenv("TOKENHUB_PROVIDER_CATALOG_UPSTREAM_URL", previousURL); err != nil {
				t.Errorf("restore upstream URL: %v", err)
			}
		}
		if hadInterval {
			if err := os.Setenv("TOKENHUB_PROVIDER_CATALOG_SYNC_INTERVAL_SECONDS", previousInterval); err != nil {
				t.Errorf("restore sync interval: %v", err)
			}
		}
	})

	config := ConfigFromEnv()
	if config.ProviderCatalogUpstreamURL != providerCatalogUpstreamURL {
		t.Fatalf("unset upstream URL = %q, want %q", config.ProviderCatalogUpstreamURL, providerCatalogUpstreamURL)
	}
	if config.ProviderCatalogSyncIntervalSeconds != defaultProviderCatalogSyncIntervalSeconds {
		t.Fatalf("unset interval = %d, want %d", config.ProviderCatalogSyncIntervalSeconds, defaultProviderCatalogSyncIntervalSeconds)
	}
}

// TestConfigFromEnvRejectsMalformedProviderCatalogInterval keeps a malformed value from
// being read as the documented zero-shaped disable switch.
func TestConfigFromEnvRejectsMalformedProviderCatalogInterval(t *testing.T) {
	for _, value := range []string{"-1", "daily", "86400s"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("TOKENHUB_PROVIDER_CATALOG_SYNC_INTERVAL_SECONDS", value)
			config := ConfigFromEnv()
			if config.ProviderCatalogSyncIntervalSeconds != defaultProviderCatalogSyncIntervalSeconds {
				t.Fatalf("malformed interval %q = %d, want the default %d", value, config.ProviderCatalogSyncIntervalSeconds, defaultProviderCatalogSyncIntervalSeconds)
			}
		})
	}
}

func TestProductionConfigRejectsPlaceholderCredentials(t *testing.T) {
	config := Config{
		Environment:            "prod",
		AdminToken:             "change-me-tokenhub-admin-token",
		SecretKey:              "change-me-tokenhub-secret-key",
		BootstrapAdminPassword: "admin123456",
	}
	err := config.ValidateForStartup()
	if err == nil {
		t.Fatal("expected production credential validation to fail")
	}
	for _, name := range []string{"TOKENHUB_ADMIN_TOKEN", "TOKENHUB_SECRET_KEY", "TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD"} {
		if !strings.Contains(err.Error(), name) {
			t.Fatalf("expected validation error to mention %s: %v", name, err)
		}
	}
	if !strings.Contains(err.Error(), "default placeholder value") {
		t.Fatalf("expected validation error to explain placeholder rejection: %v", err)
	}
}

func TestProductionConfigReportsMinimumCredentialLengths(t *testing.T) {
	config := Config{
		Environment:            "prod",
		AdminToken:             "short-token",
		SecretKey:              "short-secret",
		BootstrapAdminPassword: "short",
	}
	err := config.ValidateForStartup()
	if err == nil {
		t.Fatal("expected short production credentials to fail")
	}
	for _, expected := range []string{
		"TOKENHUB_ADMIN_TOKEN must be at least 32 bytes",
		"TOKENHUB_SECRET_KEY must be at least 32 bytes",
		"TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD must be at least 12 bytes",
	} {
		if !strings.Contains(err.Error(), expected) {
			t.Fatalf("expected validation error to contain %q: %v", expected, err)
		}
	}
	for _, secret := range []string{config.AdminToken, config.SecretKey, config.BootstrapAdminPassword} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("validation error must not expose credential value %q: %v", secret, err)
		}
	}
}

func TestProductionConfigAcceptsStrongCredentials(t *testing.T) {
	config := Config{
		Environment:            "production",
		AdminToken:             strings.Repeat("a", 32),
		SecretKey:              strings.Repeat("s", 32),
		BootstrapAdminPassword: "strong-admin-password",
	}
	if err := config.ValidateForStartup(); err != nil {
		t.Fatalf("expected strong production credentials to pass: %v", err)
	}
}

func TestProductionConfigAcceptsDisabledOptionalBootstrapCredentials(t *testing.T) {
	config := Config{
		Environment: "production",
		SecretKey:   strings.Repeat("s", 32),
	}
	if err := config.ValidateForStartup(); err != nil {
		t.Fatalf("expected optional bootstrap credentials to be disabled: %v", err)
	}
}

func TestProductionConfigRejectsWeakEnabledOptionalCredentials(t *testing.T) {
	config := Config{
		Environment:            "production",
		AdminToken:             "short-token",
		BootstrapAdminPassword: "short",
		SecretKey:              strings.Repeat("s", 32),
	}
	err := config.ValidateForStartup()
	if err == nil || !strings.Contains(err.Error(), "TOKENHUB_ADMIN_TOKEN") || !strings.Contains(err.Error(), "TOKENHUB_BOOTSTRAP_ADMIN_PASSWORD") {
		t.Fatalf("expected enabled weak credentials to be rejected: %v", err)
	}
}

func TestDevelopmentConfigKeepsLocalDefaults(t *testing.T) {
	config := Config{
		Environment:            "dev",
		AdminToken:             "dev_admin_token",
		SecretKey:              "dev_tokenhub_secret_key",
		BootstrapAdminPassword: "admin123456",
	}
	if err := config.ValidateForStartup(); err != nil {
		t.Fatalf("expected development defaults to remain available: %v", err)
	}
}

func TestBlankEnvironmentIsRejected(t *testing.T) {
	for _, environment := range []string{"", " \t\n"} {
		config := Config{
			Environment:            environment,
			AdminToken:             strings.Repeat("a", 32),
			SecretKey:              strings.Repeat("s", 32),
			BootstrapAdminPassword: "strong-admin-password",
		}
		err := config.ValidateForStartup()
		if err == nil || !strings.Contains(err.Error(), "TOKENHUB_ENV") {
			t.Fatalf("expected %q environment to be rejected, got %v", environment, err)
		}
	}
}

func TestGetenvBytes(t *testing.T) {
	const fallback int64 = 8 << 20
	cases := []struct {
		name string
		set  bool
		val  string
		want int64
	}{
		{"unset", false, "", fallback},
		{"empty", true, "", fallback},
		{"raw", true, "1048576", 1 << 20},
		{"kib", true, "16k", 16 << 10},
		{"mb", true, "32mb", 32 << 20},
		{"mib_caps", true, "8MiB", 8 << 20},
		{"gib_clamped", true, "1g", maxConfigurableRequestBytes},
		{"bytes_suffix", true, "2048b", 2048},
		{"garbage", true, "abc", fallback},
		{"zero", true, "0", fallback},
		{"negative", true, "-5", fallback},
		{"above_ceiling", true, "9999g", maxConfigurableRequestBytes},
		// Representable in int64 (~5.4e18 < math.MaxInt64) but above the ceiling:
		// must clamp to the ceiling, not fall back. Regression for the old
		// (1<<62)/multiplier overflow guard that wrongly rejected it.
		{"representable_above_ceiling", true, "5000000000g", maxConfigurableRequestBytes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv("TOKENHUB_TEST_BYTES", tc.val)
			} else {
				t.Setenv("TOKENHUB_TEST_BYTES", "")
			}
			if got := getenvBytes("TOKENHUB_TEST_BYTES", fallback); got != tc.want {
				t.Fatalf("getenvBytes(%q)=%d, want %d", tc.val, got, tc.want)
			}
		})
	}
}

func TestParseByteSize(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"1048576", 1 << 20, true},
		{"16k", 16 << 10, true},
		{"512m", 512 << 20, true},
		{"1g", 1 << 30, true},
		{"2048b", 2048, true},
		{"8MiB", 8 << 20, true},
		{"", 0, false},
		{"abc", 0, false},
		{"99999999999g", 0, false},              // overflow beyond int64
		{"5000000000g", 5000000000 << 30, true}, // representable above ceiling; clamp happens in getenvBytes
		{"8kk", 0, false},                       // malformed suffix
		{"8ib", 0, false},                       // malformed suffix
		{"8big", 0, false},                      // malformed suffix
		{"8mbb", 0, false},                      // malformed suffix
		{"k", 0, false},                         // suffix without digits
		{"-5", 0, false},                        // negative
	}
	for _, tc := range cases {
		got, ok := parseByteSize(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseByteSize(%q)=(%d,%v), want (%d,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func withWorkingDir(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Fatalf("restore working dir: %v", err)
		}
	})
}

// Metrics expose model names, provider identifiers and spend, so a deployment must opt
// in rather than inherit the endpoint.
func TestConfigMetricsAreDisabledByDefault(t *testing.T) {
	t.Setenv("TOKENHUB_METRICS_ENABLED", "")
	t.Setenv("TOKENHUB_METRICS_TOKEN", "")
	t.Setenv("TOKENHUB_METRICS_PROJECT_LABEL", "")

	config := ConfigFromEnv()
	if config.MetricsEnabled {
		t.Fatal("metrics must be off unless explicitly enabled")
	}
	if config.MetricsProjectLabel {
		t.Fatal("the project label must be off by default")
	}

	t.Setenv("TOKENHUB_METRICS_ENABLED", "true")
	if !ConfigFromEnv().MetricsEnabled {
		t.Fatal("TOKENHUB_METRICS_ENABLED=true must enable metrics")
	}
}

func TestConfigUsageRollupRunTime(t *testing.T) {
	t.Setenv("TOKENHUB_USAGE_ROLLUP_RUN_TIME", "")
	if got := ConfigFromEnv().UsageRollupRunTime; got != "04:00" {
		t.Fatalf("default rollup time = %q, want 04:00", got)
	}
	for _, value := range []string{"00:00", "23:59"} {
		t.Setenv("TOKENHUB_USAGE_ROLLUP_RUN_TIME", value)
		if err := ConfigFromEnv().ValidateForStartup(); err != nil {
			t.Fatalf("valid rollup time %q: %v", value, err)
		}
	}
	for _, value := range []string{"24:00", "4:00", "02:60", "not-a-time"} {
		t.Setenv("TOKENHUB_USAGE_ROLLUP_RUN_TIME", value)
		if err := ConfigFromEnv().ValidateForStartup(); err == nil {
			t.Fatalf("invalid rollup time %q accepted", value)
		}
	}
}

func TestConfigUsageRollupIsEnabledByDefault(t *testing.T) {
	t.Setenv("TOKENHUB_USAGE_ROLLUP", "")

	if !ConfigFromEnv().UsageRollupEnabled {
		t.Fatal("the usage rollup must be on unless explicitly disabled")
	}

	t.Setenv("TOKENHUB_USAGE_ROLLUP", "false")
	if ConfigFromEnv().UsageRollupEnabled {
		t.Fatal("TOKENHUB_USAGE_ROLLUP=false must disable the usage rollup")
	}
}
