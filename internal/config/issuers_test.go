package config_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/amagioss/opentams/internal/auth"
	"github.com/amagioss/opentams/internal/config"
)

var allConfigVars = []string{
	"SERVER_PORT", "SERVER_TLS_CERT_FILE", "SERVER_TLS_KEY_FILE", "SERVER_GRACEFUL_SHUTDOWN_PERIOD",
	"SERVER_RATE_LIMIT_RPS", "SERVER_RATE_LIMIT_BURST",
	"DB_HOST", "DB_PORT", "DB_NAME", "DB_USER", "DB_PASSWORD", "DB_SSLMODE", "DB_POOL_MIN", "DB_POOL_MAX",
	"OBJECT_STORE_BUCKET", "OBJECT_STORE_REGION", "OBJECT_STORE_ENDPOINT", "OBJECT_STORE_ACCESS_KEY_ID",
	"OBJECT_STORE_SECRET_ACCESS_KEY", "OBJECT_STORE_PRESIGN_EXPIRY", "OPENTAMS_OBJECT_STORE_ID",
	"STORAGE_BACKEND_PROVIDER", "STORAGE_BACKEND_PRODUCT",
	"AUTH_EXTERNAL_ISSUER_URL", "AUTH_EXTERNAL_AUDIENCE", "AUTH_ISSUERS_FILE", "AUTH_JWKS_TTL",
	"AUTH_INTERNAL_ISSUER_URL", "AUTH_INTERNAL_AUDIENCE", "AUTH_INTERNAL_ALLOWED_SUBJECTS",
	"APP_ENV", "LOG_LEVEL",
	"IDEMPOTENCY_KEY_TTL", "IDEMPOTENCY_STALE_THRESHOLD", "IDEMPOTENCY_REAPER_INTERVAL",
	"GC_POLL_INTERVAL", "GC_BATCH_SIZE", "GC_ALLOCATION_GRACE",
}

// setValidEnv (F6) clears every variable that Load reads, then sets the
// minimum for process p with APP_ENV=production.
func setValidEnv(t *testing.T, p config.Process) {
	t.Helper()
	for _, k := range allConfigVars {
		t.Setenv(k, "")
	}
	t.Setenv("APP_ENV", "production")
	t.Setenv("DB_HOST", "db.example.com")
	t.Setenv("DB_NAME", "opentams")
	t.Setenv("DB_USER", "opentams")
	t.Setenv("DB_PASSWORD", "s3cr3t")
	if p == config.ProcessServe || p == config.ProcessGC {
		t.Setenv("OBJECT_STORE_BUCKET", "my-bucket")
		t.Setenv("OBJECT_STORE_REGION", "us-east-1")
		t.Setenv("STORAGE_BACKEND_PROVIDER", "aws")
	}
	if p == config.ProcessServe {
		t.Setenv("AUTH_EXTERNAL_ISSUER_URL", "https://external.issuer.example.com")
		t.Setenv("AUTH_EXTERNAL_AUDIENCE", "external-audience")
	}
}

// writeIssuersFile (F5) writes content to a temp file and returns its path.
func writeIssuersFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "issuers.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func loadServeWithFile(t *testing.T, content string) (*config.Config, error) {
	t.Helper()
	setValidEnv(t, config.ProcessServe)
	t.Setenv("AUTH_ISSUERS_FILE", writeIssuersFile(t, content))
	return config.Load(config.ProcessServe)
}

const exampleIssuersFile = `internal:
  - name: cluster-a
    issuerURL: https://oidc.cluster-a.example.com
    audience: opentams
    allowedSubjects:
      - system:serviceaccount:media:loader
      - system:serviceaccount:media:reader
  - name: m2m
    issuerURL: https://idp.example.com/realms/m2m
    audience: opentams-m2m
    allowedSubjects:
      - svc-transcoder
`

func entryYAML(name, url, aud string, subjects ...string) string {
	var b strings.Builder
	b.WriteString("  - name: " + name + "\n")
	b.WriteString("    issuerURL: " + url + "\n")
	b.WriteString("    audience: " + aud + "\n")
	b.WriteString("    allowedSubjects:\n")
	for _, s := range subjects {
		b.WriteString("      - " + s + "\n")
	}
	return b.String()
}

func oneEntry(name, url, aud string) string {
	return "internal:\n" + entryYAML(name, url, aud, "svc-a")
}

// TC-MIA-001: a valid file with two entries loads.
func Test_TC_MIA_001_ValidFileLoads(t *testing.T) {
	setValidEnv(t, config.ProcessServe)
	path := writeIssuersFile(t, exampleIssuersFile)
	t.Setenv("AUTH_ISSUERS_FILE", path)

	cfg, err := config.Load(config.ProcessServe)

	require.NoError(t, err)
	assert.Equal(t, path, cfg.AuthIssuersFile)
	assert.Equal(t, []config.InternalIssuer{
		{
			Name: "cluster-a", IssuerURL: "https://oidc.cluster-a.example.com", Audience: "opentams",
			AllowedSubjects: []string{"system:serviceaccount:media:loader", "system:serviceaccount:media:reader"},
		},
		{
			Name: "m2m", IssuerURL: "https://idp.example.com/realms/m2m", Audience: "opentams-m2m",
			AllowedSubjects: []string{"svc-transcoder"},
		},
	}, cfg.AuthInternalIssuers)
}

// TC-MIA-002: without AUTH_ISSUERS_FILE there are no internal issuers.
func Test_TC_MIA_002_NoFileMeansNoInternalIssuers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		unset bool
	}{{"not set", true}, {"empty", false}} {
		t.Run(tc.name, func(t *testing.T) {
			setValidEnv(t, config.ProcessServe)
			if tc.unset {
				require.NoError(t, os.Unsetenv("AUTH_ISSUERS_FILE"))
			} else {
				t.Setenv("AUTH_ISSUERS_FILE", "")
			}

			cfg, err := config.Load(config.ProcessServe)

			require.NoError(t, err)
			assert.Nil(t, cfg.AuthInternalIssuers)
		})
	}
}

// TC-MIA-003: a missing file is an access error with the path.
func Test_TC_MIA_003_MissingFileIsAccessError(t *testing.T) {
	setValidEnv(t, config.ProcessServe)
	path := filepath.Join(t.TempDir(), "nope.yaml")
	t.Setenv("AUTH_ISSUERS_FILE", path)

	_, err := config.Load(config.ProcessServe)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: open "+path+": no such file or directory")
	assert.True(t, errors.Is(err, fs.ErrNotExist))
}

// TC-MIA-004: a directory is an access error.
func Test_TC_MIA_004_DirectoryIsAccessError(t *testing.T) {
	setValidEnv(t, config.ProcessServe)
	dir := t.TempDir()
	t.Setenv("AUTH_ISSUERS_FILE", dir)

	_, err := config.Load(config.ProcessServe)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: ")
	assert.Contains(t, err.Error(), dir)
	assert.NotContains(t, err.Error(), "internal[")
	assert.NotContains(t, err.Error(), "at least one issuer")
}

// TC-MIA-005: a YAML syntax error keeps the line.
func Test_TC_MIA_005_SyntaxErrorKeepsLine(t *testing.T) {
	_, err := loadServeWithFile(t, "internal:\n  - name: a\n    issuerURL: https://a.example.com\n    audience: [opentams\n")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: ")
	assert.Contains(t, err.Error(), "line ")
	assert.NotContains(t, err.Error(), "is required")
}

// TC-MIA-006: unknown keys are refused.
func Test_TC_MIA_006_UnknownKeysRefused(t *testing.T) {
	for _, tc := range []struct {
		name, content, want string
	}{
		{"top level", "issuers: []\n", "field issuers not found"},
		{"entry", "internal:\n  - name: a\n    issuerURL: https://a.example.com\n    audiences: [x]\n", "field audiences not found"},
		{"wrong case", "internal:\n  - name: a\n    issuerUrl: https://a.example.com\n", "field issuerUrl not found"},
		{"external", "internal: []\nexternal: {}\n", "field external not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadServeWithFile(t, tc.content)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: ")
			assert.Contains(t, err.Error(), "line ")
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// TC-MIA-007: two documents are refused.
func Test_TC_MIA_007_TwoDocumentsRefused(t *testing.T) {
	_, err := loadServeWithFile(t, exampleIssuersFile+"---\n"+exampleIssuersFile)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: the file must contain exactly one YAML document")
}

// TC-MIA-008: zero entries are refused.
func Test_TC_MIA_008_ZeroEntriesRefused(t *testing.T) {
	for name, content := range map[string]string{
		"empty file":    "",
		"only comment":  "# nothing here\n",
		"null internal": "internal:\n",
		"empty list":    "internal: []\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadServeWithFile(t, content)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal: at least one issuer is required")
		})
	}
}

// TC-MIA-009: the name is a DNS label.
func Test_TC_MIA_009_NameIsDNSLabel(t *testing.T) {
	for _, name := range []string{"a", "cluster-a", "a1", strings.Repeat("a", 63)} {
		t.Run("accepted "+name, func(t *testing.T) {
			_, err := loadServeWithFile(t, oneEntry(name, "https://a.example.com", "aud"))
			require.NoError(t, err)
		})
	}
	t.Run("empty", func(t *testing.T) {
		_, err := loadServeWithFile(t, oneEntry(`""`, "https://a.example.com", "aud"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0]: name: is required")
	})
	for _, name := range []string{"A", "a_b", "-a", "a-", "a.b", strings.Repeat("a", 64), "_unmatched"} {
		t.Run("rejected "+name, func(t *testing.T) {
			_, err := loadServeWithFile(t, oneEntry(`"`+name+`"`, "https://a.example.com", "aud"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0] ("+name+
				`): name: must be a DNS label (1-63 characters from a-z, 0-9 and "-", starting and ending with a letter or digit)`)
		})
	}
}

// TC-MIA-010: a duplicate name names the first entry.
func Test_TC_MIA_010_DuplicateNameNamesFirstEntry(t *testing.T) {
	content := "internal:\n" +
		entryYAML("a", "https://a.example.com", "aud", "s") +
		entryYAML("b", "https://b.example.com", "aud", "s") +
		entryYAML("a", "https://c.example.com", "aud", "s")

	_, err := loadServeWithFile(t, content)

	require.Error(t, err)
	assert.Equal(t, 1, strings.Count(err.Error(), "name:"))
	assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[2] (a): name: duplicates internal[0]")
}

// TC-MIA-011: the issuer URL is absolute http or https.
func Test_TC_MIA_011_IssuerURLIsAbsoluteHTTP(t *testing.T) {
	for _, u := range []string{"https://oidc.example.com", "http://idp:8080/realms/x", "https://oidc.example.com/"} {
		t.Run("accepted "+u, func(t *testing.T) {
			_, err := loadServeWithFile(t, oneEntry("a", u, "aud"))
			require.NoError(t, err)
		})
	}
	t.Run("empty", func(t *testing.T) {
		_, err := loadServeWithFile(t, oneEntry("a", `""`, "aud"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0] (a): issuerURL: is required")
	})
	for _, u := range []string{
		"oidc.example.com", "ftp://x", "https://", "/path", "://x",
		"https://x/y?a=1", "https://x/y?", "https://x/y#", "https://x/y#f",
	} {
		t.Run("rejected "+u, func(t *testing.T) {
			_, err := loadServeWithFile(t, oneEntry("a", `"`+u+`"`, "aud"))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0] (a): issuerURL: must be an absolute http or https URL with no query or fragment, got \""+u+"\"")
		})
	}
}

// TC-MIA-012: duplicate issuer URLs use an exact comparison.
func Test_TC_MIA_012_DuplicateIssuerURLExact(t *testing.T) {
	t.Run("same", func(t *testing.T) {
		_, err := loadServeWithFile(t, "internal:\n"+
			entryYAML("a", "https://a.example.com", "aud", "s")+
			entryYAML("b", "https://a.example.com", "aud2", "s"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[1] (b): issuerURL: duplicates internal[0]")
	})
	t.Run("trailing slash differs", func(t *testing.T) {
		_, err := loadServeWithFile(t, "internal:\n"+
			entryYAML("a", "https://a.example.com", "aud", "s")+
			entryYAML("b", "https://a.example.com/", "aud", "s"))
		require.NoError(t, err)
	})
}

// TC-MIA-013: the audience is required.
func Test_TC_MIA_013_AudienceRequired(t *testing.T) {
	for name, content := range map[string]string{
		"empty": oneEntry("a", "https://a.example.com", `""`),
		"absent": "internal:\n  - name: a\n    issuerURL: https://a.example.com\n" +
			"    allowedSubjects: [s]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadServeWithFile(t, content)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0] (a): audience: is required")
		})
	}
}

// TC-MIA-014: the subject list is not empty and has no empty item.
func Test_TC_MIA_014_SubjectList(t *testing.T) {
	head := "internal:\n  - name: a\n    issuerURL: https://a.example.com\n    audience: aud\n"
	for _, tc := range []struct{ name, tail, want string }{
		{"absent", "", "allowedSubjects: at least one subject is required"},
		{"empty list", "    allowedSubjects: []\n", "allowedSubjects: at least one subject is required"},
		{"empty item", "    allowedSubjects: [\"\"]\n", "allowedSubjects[0]: must not be empty"},
		{"second empty", "    allowedSubjects: [\"a\", \"\"]\n", "allowedSubjects[1]: must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadServeWithFile(t, head+tc.tail)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0] (a): "+tc.want)
		})
	}
}

// TC-MIA-015: an entry equal to the external issuer is refused.
func Test_TC_MIA_015_EntryEqualToExternalRefused(t *testing.T) {
	const want = "issuerURL and audience: must not equal AUTH_EXTERNAL_ISSUER_URL and AUTH_EXTERNAL_AUDIENCE"
	for _, tc := range []struct {
		name, extURL, extAud, url, aud string
		dev, refused                   bool
	}{
		{"same pair", "https://e", "aud1", "https://e", "aud1", false, true},
		{"other audience", "https://e", "aud1", "https://e", "aud2", false, false},
		{"trailing slash", "https://e", "aud1", "https://e/", "aud1", false, false},
		{"external not set", "", "", "https://e", "aud1", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setValidEnv(t, config.ProcessServe)
			t.Setenv("AUTH_EXTERNAL_ISSUER_URL", tc.extURL)
			t.Setenv("AUTH_EXTERNAL_AUDIENCE", tc.extAud)
			if tc.dev {
				t.Setenv("APP_ENV", "development")
			}
			t.Setenv("AUTH_ISSUERS_FILE", writeIssuersFile(t, oneEntry("a", tc.url, tc.aud)))

			_, err := config.Load(config.ProcessServe)

			if tc.refused {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "AUTH_ISSUERS_FILE: internal[0] (a): "+want)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TC-MIA-016: all rule errors come together, and a decode error stops the rules.
func Test_TC_MIA_016_RuleErrorsJoinedDecodeStops(t *testing.T) {
	t.Run("rule errors together", func(t *testing.T) {
		content := "internal:\n" +
			"  - name: a\n    issuerURL: https://a.example.com\n    audience: \"\"\n    allowedSubjects: [s]\n" +
			"  - name: b\n    issuerURL: https://b.example.com\n    audience: aud\n    allowedSubjects: []\n"

		_, err := loadServeWithFile(t, content)

		require.Error(t, err)
		lines := strings.Split(err.Error(), "\n")
		require.Len(t, lines, 2)
		assert.Equal(t, "AUTH_ISSUERS_FILE: internal[0] (a): audience: is required", lines[0])
		assert.Equal(t, "AUTH_ISSUERS_FILE: internal[1] (b): allowedSubjects: at least one subject is required", lines[1])
	})
	t.Run("decode error stops rules", func(t *testing.T) {
		content := "internal:\n  - name: a\n    issuerURL: https://a.example.com\n    audience: \"\"\n    bogus: 1\n"

		_, err := loadServeWithFile(t, content)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "field bogus not found")
		assert.NotContains(t, err.Error(), "is required")
	})
}

// TC-MIA-017: file errors join the other configuration errors.
func Test_TC_MIA_017_FileErrorsJoinOtherErrors(t *testing.T) {
	setValidEnv(t, config.ProcessServe)
	t.Setenv("DB_HOST", "")
	t.Setenv("AUTH_ISSUERS_FILE", writeIssuersFile(t, oneEntry("a", "https://a.example.com", `""`)))

	_, err := config.Load(config.ProcessServe)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "DB_HOST is required")
	assert.Contains(t, err.Error(), "internal[0] (a): audience: is required")
}

// TC-MIA-018: an entry cannot take the name of the unmatched-issuer metric sentinel.
func Test_TC_MIA_018_IssuerNameCannotCollideWithUnmatchedSentinel(t *testing.T) {
	_, err := loadServeWithFile(t, oneEntry(auth.UnmatchedIssuer, "https://a.example.com", "aud"))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "name: must be a DNS label")
}

// TC-MIA-019: the old variables have no effect.
func Test_TC_MIA_019_OldVariablesHaveNoEffect(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"all three": {
			"AUTH_INTERNAL_ISSUER_URL": "https://i", "AUTH_INTERNAL_AUDIENCE": "a",
			"AUTH_INTERNAL_ALLOWED_SUBJECTS": "s",
		},
		"only issuer url": {"AUTH_INTERNAL_ISSUER_URL": "https://i"},
	} {
		t.Run(name, func(t *testing.T) {
			setValidEnv(t, config.ProcessServe)
			for k, v := range env {
				t.Setenv(k, v)
			}

			cfg, err := config.Load(config.ProcessServe)

			require.NoError(t, err)
			assert.Nil(t, cfg.AuthInternalIssuers)
		})
	}
	t.Run("config type has no other internal field", func(t *testing.T) {
		typ := reflect.TypeOf(config.Config{})
		for i := 0; i < typ.NumField(); i++ {
			if strings.Contains(typ.Field(i).Name, "Internal") {
				assert.Equal(t, "AuthInternalIssuers", typ.Field(i).Name)
			}
		}
	})
}

// TC-MIA-020: development mode reads and examines the file.
func Test_TC_MIA_020_DevelopmentReadsFile(t *testing.T) {
	devEnv := func(t *testing.T) {
		setValidEnv(t, config.ProcessServe)
		t.Setenv("APP_ENV", "development")
		t.Setenv("AUTH_EXTERNAL_ISSUER_URL", "")
		t.Setenv("AUTH_EXTERNAL_AUDIENCE", "")
	}
	t.Run("valid", func(t *testing.T) {
		devEnv(t)
		t.Setenv("AUTH_ISSUERS_FILE", writeIssuersFile(t, oneEntry("a", "https://a.example.com", "aud")))

		cfg, err := config.Load(config.ProcessServe)

		require.NoError(t, err)
		assert.Len(t, cfg.AuthInternalIssuers, 1)
	})
	t.Run("invalid", func(t *testing.T) {
		devEnv(t)
		t.Setenv("AUTH_ISSUERS_FILE", writeIssuersFile(t, oneEntry("a", "https://a.example.com", `""`)))

		_, err := config.Load(config.ProcessServe)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "audience: is required")
	})
}

// TC-MIA-021: an unknown process is refused.
func Test_TC_MIA_021_UnknownProcessRefused(t *testing.T) {
	for p, want := range map[config.Process]string{
		0:  "config: unknown process 0",
		99: "config: unknown process 99",
	} {
		_, err := config.Load(p)

		require.Error(t, err)
		assert.Equal(t, want, err.Error())
	}
}

// TC-MIA-022: each process examines only its groups.
func Test_TC_MIA_022_ProcessScope(t *testing.T) {
	type row struct {
		env, value                  string
		serveErr, gcErr, migrateErr bool
	}
	rows := []row{
		{"DB_POOL_MAX", "0", true, true, true},
		{"LOG_LEVEL", "loud", true, true, true},
		{"SERVER_PORT", "0", true, true, false},
		{"OBJECT_STORE_REGION", "", true, true, false},
		{"OBJECT_STORE_PRESIGN_EXPIRY", "10s", true, true, false},
		{"SERVER_TLS_CERT_FILE", "/x", true, false, false},
		{"IDEMPOTENCY_KEY_TTL", "bad", true, false, false},
		{"AUTH_EXTERNAL_ISSUER_URL", "", true, false, false},
		{"AUTH_JWKS_TTL", "10s", true, false, false},
		{"AUTH_ISSUERS_FILE", "/nope", true, false, false},
		{"GC_BATCH_SIZE", "0", false, true, false},
	}
	procs := []struct {
		name string
		p    config.Process
		errs func(row) bool
	}{
		{"serve", config.ProcessServe, func(r row) bool { return r.serveErr }},
		{"gc", config.ProcessGC, func(r row) bool { return r.gcErr }},
		{"migrate", config.ProcessMigrate, func(r row) bool { return r.migrateErr }},
	}
	for _, r := range rows {
		for _, pr := range procs {
			t.Run(r.env+"="+r.value+"/"+pr.name, func(t *testing.T) {
				setValidEnv(t, pr.p)
				t.Setenv(r.env, r.value)

				_, err := config.Load(pr.p)

				if pr.errs(r) {
					require.Error(t, err)
					assert.Contains(t, err.Error(), r.env)
					return
				}
				require.NoError(t, err)
			})
		}
	}
}

// TC-MIA-023: fields of an ignored group keep their zero value.
func Test_TC_MIA_023_IgnoredGroupsStayZero(t *testing.T) {
	t.Run("gc", func(t *testing.T) {
		setValidEnv(t, config.ProcessGC)
		t.Setenv("AUTH_JWKS_TTL", "20m")
		t.Setenv("AUTH_ISSUERS_FILE", writeIssuersFile(t, exampleIssuersFile))
		t.Setenv("IDEMPOTENCY_KEY_TTL", "2h")

		cfg, err := config.Load(config.ProcessGC)

		require.NoError(t, err)
		assert.Zero(t, cfg.AuthJWKSTTL)
		assert.Empty(t, cfg.AuthIssuersFile)
		assert.Nil(t, cfg.AuthInternalIssuers)
		assert.Zero(t, cfg.IdempotencyKeyTTL)
	})
	t.Run("migrate", func(t *testing.T) {
		setValidEnv(t, config.ProcessMigrate)
		t.Setenv("OBJECT_STORE_BUCKET", "b")
		t.Setenv("OBJECT_STORE_REGION", "r")
		t.Setenv("STORAGE_BACKEND_PROVIDER", "aws")
		t.Setenv("OBJECT_STORE_PRESIGN_EXPIRY", "2h")
		t.Setenv("SERVER_PORT", "9090")
		t.Setenv("GC_BATCH_SIZE", "5")

		cfg, err := config.Load(config.ProcessMigrate)

		require.NoError(t, err)
		assert.Empty(t, cfg.ObjectStoreBucket)
		assert.Empty(t, cfg.ObjectStoreRegion)
		assert.Empty(t, cfg.StorageBackendProvider)
		assert.Empty(t, cfg.ObjectStoreID)
		assert.Zero(t, cfg.ObjectStorePresignExpiry)
		assert.Zero(t, cfg.ServerPort)
		assert.Zero(t, cfg.GCBatchSize)
		assert.Equal(t, "db.example.com", cfg.DBHost)
	})
}

// TC-MIA-024: AUTH_JWKS_TTL limits.
func Test_TC_MIA_024_JWKSTTLLimits(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		setValidEnv(t, config.ProcessServe)
		cfg, err := config.Load(config.ProcessServe)
		require.NoError(t, err)
		assert.Equal(t, 15*time.Minute, cfg.AuthJWKSTTL)
	})
	for _, v := range []string{"30s", "1h", "15m"} {
		t.Run("accepted "+v, func(t *testing.T) {
			setValidEnv(t, config.ProcessServe)
			t.Setenv("AUTH_JWKS_TTL", v)
			_, err := config.Load(config.ProcessServe)
			require.NoError(t, err)
		})
	}
	for v, got := range map[string]string{"29s": "29s", "1h0m1s": "1h0m1s", "15h": "15h0m0s"} {
		t.Run("rejected "+v, func(t *testing.T) {
			setValidEnv(t, config.ProcessServe)
			t.Setenv("AUTH_JWKS_TTL", v)
			_, err := config.Load(config.ProcessServe)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "AUTH_JWKS_TTL: must be between 30s and 1h, got "+got)
		})
	}
}

// TC-MIA-025: serve in production needs the external issuer.
func Test_TC_MIA_025_ServeNeedsExternalIssuer(t *testing.T) {
	t.Run("serve", func(t *testing.T) {
		setValidEnv(t, config.ProcessServe)
		t.Setenv("AUTH_EXTERNAL_ISSUER_URL", "")
		_, err := config.Load(config.ProcessServe)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "AUTH_EXTERNAL_ISSUER_URL is required in production")
	})
	for name, p := range map[string]config.Process{"gc": config.ProcessGC, "migrate": config.ProcessMigrate} {
		t.Run(name, func(t *testing.T) {
			setValidEnv(t, p)
			t.Setenv("AUTH_EXTERNAL_ISSUER_URL", "")
			_, err := config.Load(p)
			require.NoError(t, err)
		})
	}
}
