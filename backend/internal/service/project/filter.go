package project

import (
	"path"
	"regexp"
	"strings"
)

const FilterVersion = "zip-filter-v1"
const (
	ReasonDirectory        = "excluded_directory"
	ReasonSensitivePath    = "sensitive_path"
	ReasonSensitiveContent = "sensitive_content"
	ReasonBinary           = "binary"
	ReasonArchive          = "embedded_archive"
	ReasonUnsupported      = "unsupported_type"
	ReasonEncoding         = "non_utf8"
	ReasonTooLarge         = "file_too_large"
)

var languages = map[string]string{".go": "go", ".py": "python", ".java": "java", ".js": "javascript", ".jsx": "javascript", ".ts": "typescript", ".tsx": "typescript", ".c": "c", ".h": "c", ".cc": "cpp", ".cpp": "cpp", ".hpp": "cpp", ".cs": "csharp", ".rs": "rust", ".rb": "ruby", ".php": "php", ".kt": "kotlin", ".swift": "swift", ".html": "html", ".css": "css", ".scss": "scss", ".vue": "vue", ".svelte": "svelte", ".md": "markdown", ".rst": "text", ".txt": "text", ".sql": "sql", ".yaml": "yaml", ".yml": "yaml", ".json": "json", ".toml": "toml", ".xml": "xml", ".ini": "ini", ".cfg": "config", ".conf": "config", ".sh": "shell", ".bash": "shell", ".ps1": "powershell", ".bat": "batch", ".proto": "protobuf", ".mod": "go-module", ".sum": "go-sum", ".lock": "lock"}
var ignoredDirs = map[string]bool{".git": true, ".svn": true, ".hg": true, "node_modules": true, ".venv": true, "venv": true, "__pycache__": true, ".pytest_cache": true, ".mypy_cache": true, ".cache": true, ".next": true, ".nuxt": true, "dist": true, "build": true, "target": true, "vendor": true}

func classify(p string) (language, reason string) {
	base := strings.ToLower(path.Base(p))
	ext := strings.ToLower(path.Ext(p))
	language = languages[ext]
	for _, part := range strings.Split(p, "/")[:len(strings.Split(p, "/"))-1] {
		if part == ".ssh" || part == ".aws" || part == ".kube" {
			return language, ReasonSensitivePath
		}
		if ignoredDirs[strings.ToLower(part)] {
			return language, ReasonDirectory
		}
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env") || base == "id_rsa" || base == "id_ed25519" || base == "credentials" || base == "credentials.json" || base == "service-account.json" || base == "service_account.json" || strings.HasPrefix(base, "client_secret") && ext == ".json" || base == ".npmrc" || base == ".netrc" || ext == ".key" || ext == ".p12" || ext == ".pfx" || ext == ".pem" {
		return language, ReasonSensitivePath
	}
	switch ext {
	case ".zip", ".gz", ".tgz", ".tar", ".7z", ".rar", ".bz2", ".xz":
		return language, ReasonArchive
	case ".png", ".jpg", ".jpeg", ".gif", ".ico", ".pdf", ".mp3", ".mp4", ".wav", ".webp", ".woff", ".woff2", ".ttf", ".exe", ".dll", ".so", ".o", ".a", ".class", ".pyc", ".jar":
		return language, ReasonBinary
	}
	if language != "" {
		return language, ""
	}
	switch base {
	case "dockerfile", "makefile", "readme", "license", "gemfile", "procfile", ".gitignore", ".dockerignore":
		return "text", ""
	}
	return "", ReasonUnsupported
}

// Deliberately few high-confidence rules. This is not a complete secret scanner.
// Generic words/identifiers like password, token and secret are not secrets.
var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY-----`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`),
	regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{32,}\b`),
}

func sensitive(raw []byte) bool {
	for _, re := range credentialPatterns {
		if re.Match(raw) {
			return true
		}
	}
	return false
}
