package tools

import (
	"os"
	"path/filepath"
	"strings"
)

// BashRiskLevel classifies a shell command into deterministic policy tiers.
type BashRiskLevel string

const (
	BashRiskReadOnly BashRiskLevel = "read_only" // provably read-only; no approval required
	BashRiskStandard BashRiskLevel = "standard"  // normal mutation; requires approval, may qualify for session prefix grant
	BashRiskHigh     BashRiskLevel = "high"      // high-risk command; always prompts with warning and never qualifies for prefix grant
)

// BashPolicyAssessment captures deterministic safety and prefix-grant metadata for a bash command.
type BashPolicyAssessment struct {
	Risk            BashRiskLevel
	Reason          string   // non-empty human-readable warning when Risk == BashRiskHigh
	GrantPrefix     string   // canonical grant prefix offered for session approval (non-empty only when single safe prefix)
	SegmentPrefixes []string // all unique mutating command prefixes required to auto-approve a command chain
}

// IsReadOnlyBashCommand inspects a shell command string (including pipelines and
// boolean chains like `&&`, `||`, `;`) and returns true ONLY when every segment is
// provably a read-only inspection command with no file redirections, command substitutions,
// or mutating flags.
func IsReadOnlyBashCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	// Never treat commands referencing sensitive credential stores as silently read-only.
	if detectSensitiveCredentialPath(trimmed) != "" {
		return false
	}

	cleaned := stripSafeRedirections(trimmed)

	// Reject any command substitution, subshells, process substitution, backgrounding, or remaining redirections.
	if hasUnsafeShellMetachar(cleaned) {
		return false
	}

	segments, ok := splitShellChain(cleaned)
	if !ok || len(segments) == 0 {
		return false
	}

	for _, seg := range segments {
		tokens, ok := tokenizeShellSegment(seg)
		if !ok || len(tokens) == 0 {
			return false
		}
		if !isReadOnlySegment(tokens) {
			return false
		}
	}
	return true
}

// AssessBashCommand classifies a bash command for deterministic safety warnings and
// workspace-scoped session command-prefix grants.
func AssessBashCommand(cmd, execDir, workDir string) BashPolicyAssessment {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return BashPolicyAssessment{Risk: BashRiskStandard}
	}
	if reason := detectHighRiskBash(trimmed); reason != "" {
		return BashPolicyAssessment{
			Risk:   BashRiskHigh,
			Reason: reason,
		}
	}
	if IsReadOnlyBashCommand(trimmed) {
		return BashPolicyAssessment{Risk: BashRiskReadOnly}
	}

	cleaned := stripSafeRedirections(trimmed)
	if hasUnsafeShellMetachar(cleaned) {
		return BashPolicyAssessment{Risk: BashRiskStandard}
	}

	root := canonicalPolicyPath(workDir)
	if root == "" {
		return BashPolicyAssessment{Risk: BashRiskStandard}
	}
	curDir := root
	if strings.TrimSpace(execDir) != "" {
		resolvedExec := canonicalPolicyPath(ResolvePath(workDir, execDir))
		if !isWithinPolicyDir(resolvedExec, root) {
			return BashPolicyAssessment{Risk: BashRiskStandard}
		}
		curDir = resolvedExec
	}

	segments, ok := splitShellChain(cleaned)
	if !ok || len(segments) == 0 {
		return BashPolicyAssessment{Risk: BashRiskStandard}
	}

	seen := make(map[string]bool)
	var prefixes []string

	for _, seg := range segments {
		tokens, ok := tokenizeShellSegment(seg)
		if !ok || len(tokens) == 0 {
			return BashPolicyAssessment{Risk: BashRiskStandard}
		}
		idx := 0
		for idx < len(tokens) && isEnvAssign(tokens[idx]) {
			if isDangerousEnvAssign(tokens[idx]) {
				return BashPolicyAssessment{Risk: BashRiskStandard}
			}
			idx++
		}
		if idx >= len(tokens) {
			return BashPolicyAssessment{Risk: BashRiskStandard}
		}

		bin := normalizeCommandBin(tokens[idx])
		args := tokens[idx+1:]

		if bin == "cd" {
			nextDir, ok := resolveWorkspaceCD(args, curDir, root)
			if !ok {
				return BashPolicyAssessment{Risk: BashRiskStandard}
			}
			curDir = nextDir
			continue
		}

		if isReadOnlySegment(tokens) {
			continue
		}

		prefix := extractGrantableSegmentPrefix(tokens[idx], bin, args, curDir, root)
		if prefix == "" {
			return BashPolicyAssessment{Risk: BashRiskStandard}
		}
		if !seen[prefix] {
			seen[prefix] = true
			prefixes = append(prefixes, prefix)
		}
	}

	if len(prefixes) == 0 {
		return BashPolicyAssessment{Risk: BashRiskStandard}
	}
	res := BashPolicyAssessment{
		Risk:            BashRiskStandard,
		SegmentPrefixes: prefixes,
	}
	if len(prefixes) == 1 {
		res.GrantPrefix = prefixes[0]
	}
	return res
}

// stripSafeRedirections removes provably non-mutating fd/null redirections outside quotes
// (2>&1, 1>&2, [12&]? > /dev/null) so read-only & prefix checks do not false-positive.
func stripSafeRedirections(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	inSingle := false
	inDouble := false
	escaped := false

	for i := 0; i < len(s); {
		ch := s[i]
		if escaped {
			out.WriteByte(ch)
			escaped = false
			i++
			continue
		}
		if ch == '\\' && !inSingle {
			out.WriteByte(ch)
			escaped = true
			i++
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			out.WriteByte(ch)
			i++
			continue
		}
		if !inSingle && !inDouble {
			if consumed := matchSafeRedirection(s, i); consumed > 0 {
				out.WriteByte(' ')
				i += consumed
				continue
			}
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

func isShellWordBoundaryLeft(s string, i int) bool {
	if i <= 0 {
		return true
	}
	switch s[i-1] {
	case ' ', '\t', ';', '|', '&':
		return true
	}
	return false
}

func isShellWordBoundaryRight(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	switch s[end] {
	case ' ', '\t', ';', '|', '&':
		return true
	}
	return false
}

func matchSafeRedirection(s string, i int) int {
	rem := s[i:]
	leftOK := isShellWordBoundaryLeft(s, i)

	// Exact fd duplications between stdout and stderr: 2>&1, 1>&2
	if leftOK {
		for _, tok := range []string{"2>&1", "1>&2"} {
			if strings.HasPrefix(rem, tok) && isShellWordBoundaryRight(s, i+len(tok)) {
				return len(tok)
			}
		}
	}

	// Null-sink redirections: 2>/dev/null, 1>/dev/null, &>/dev/null, >/dev/null (with optional spaces after '>')
	prefixLen := 0
	switch {
	case leftOK && (strings.HasPrefix(rem, "2>") || strings.HasPrefix(rem, "1>") || strings.HasPrefix(rem, "&>")):
		prefixLen = 2
	case strings.HasPrefix(rem, ">"):
		// Do not match '>>' or '>&' here
		if len(rem) > 1 && (rem[1] == '>' || rem[1] == '&') {
			return 0
		}
		prefixLen = 1
	default:
		return 0
	}

	j := prefixLen
	for j < len(rem) && (rem[j] == ' ' || rem[j] == '\t') {
		j++
	}
	const devNull = "/dev/null"
	if strings.HasPrefix(rem[j:], devNull) {
		end := i + j + len(devNull)
		if isShellWordBoundaryRight(s, end) {
			return j + len(devNull)
		}
	}
	return 0
}

func hasUnsafeShellMetachar(s string) bool {
	inSingle := false
	inDouble := false
	escaped := false

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle {
			continue
		}
		// Inside double quotes, backticks and $(...) still execute commands!
		if ch == '`' {
			return true
		}
		if ch == '$' && i+1 < len(s) && s[i+1] == '(' {
			return true
		}
		if inDouble {
			continue
		}
		// Outside quotes: reject redirections, subshells, newlines, and standalone '&'
		switch ch {
		case '>', '<', '(', ')', '{', '}', '\n', '\r':
			return true
		case '&':
			if i+1 < len(s) && s[i+1] == '&' {
				i++ // allow &&
				continue
			}
			return true
		}
	}
	return inSingle || inDouble
}

func splitShellChain(s string) ([]string, bool) {
	var segments []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		seg := strings.TrimSpace(cur.String())
		if seg != "" {
			segments = append(segments, seg)
		}
		cur.Reset()
	}

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' {
				flush()
				continue
			}
			if ch == '|' {
				if i+1 < len(s) && s[i+1] == '|' {
					i++
				}
				flush()
				continue
			}
			if ch == '&' && i+1 < len(s) && s[i+1] == '&' {
				i++
				flush()
				continue
			}
		}
		cur.WriteByte(ch)
	}
	if inSingle || inDouble {
		return nil, false
	}
	flush()
	return segments, true
}

func tokenizeShellSegment(seg string) ([]string, bool) {
	var tokens []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasToken := false

	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasToken = true
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t') {
			if hasToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteByte(ch)
		hasToken = true
	}
	if inSingle || inDouble {
		return nil, false
	}
	if hasToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, true
}

var simpleReadOnlyCommands = map[string]bool{
	"ls":        true,
	"pwd":       true,
	"cat":       true,
	"head":      true,
	"tail":      true,
	"wc":        true,
	"stat":      true,
	"file":      true,
	"which":     true,
	"whereis":   true,
	"type":      true,
	"echo":      true,
	"printf":    true,
	"uname":     true,
	"whoami":    true,
	"id":        true,
	"date":      true,
	"printenv":  true,
	"tree":      true,
	"du":        true,
	"df":        true,
	"ps":        true,
	"rg":        true,
	"grep":      true,
	"egrep":     true,
	"fgrep":     true,
	"ag":        true,
	"diff":      true,
	"cmp":       true,
	"sort":      true,
	"uniq":      true,
	"cut":       true,
	"tr":        true,
	"jq":        true,
	"realpath":  true,
	"dirname":   true,
	"basename":  true,
	"readlink":  true,
	"md5":       true,
	"md5sum":    true,
	"shasum":    true,
	"sha256sum": true,
	"true":      true,
	"false":     true,
	"nl":        true,
	"tac":       true,
	"rev":       true,
	"fold":      true,
	"column":    true,
	"hexdump":   true,
	"xxd":       true,
	"strings":   true,
	"hostname":  true,
	"arch":      true,
	"nproc":     true,
	"uptime":    true,
	"sw_vers":   true,
	"test":      true,
	"[":         true,
	"seq":       true,
}

func normalizeCommandBin(bin string) string {
	if slash := strings.LastIndex(bin, "/"); slash >= 0 {
		return bin[slash+1:]
	}
	return bin
}

func isReadOnlySegment(tokens []string) bool {
	// Skip leading KEY=VALUE environment assignments (e.g. `LC_ALL=C git status`),
	// rejecting loader/execution overrides.
	idx := 0
	for idx < len(tokens) && isEnvAssign(tokens[idx]) {
		if isDangerousEnvAssign(tokens[idx]) {
			return false
		}
		idx++
	}
	if idx >= len(tokens) {
		return false
	}
	bin := normalizeCommandBin(tokens[idx])
	args := tokens[idx+1:]

	if simpleReadOnlyCommands[bin] {
		// Guard against `sort -o file` writing to disk
		if bin == "sort" {
			for _, a := range args {
				if a == "-o" || strings.HasPrefix(a, "-o") || strings.HasPrefix(a, "--output") {
					return false
				}
			}
		}
		return true
	}

	switch bin {
	case "cd":
		return isReadOnlyCD(args)
	case "env":
		return isReadOnlyEnv(args)
	case "command":
		return isReadOnlyCommandBuiltin(args)
	case "fd":
		return isReadOnlyFd(args)
	case "find":
		return isReadOnlyFind(args)
	case "sed":
		// sed is read-only only without -i / --in-place
		for _, a := range args {
			if a == "-i" || strings.HasPrefix(a, "-i") || strings.HasPrefix(a, "--in-place") {
				return false
			}
		}
		return true
	case "git":
		return isReadOnlyGit(args)
	case "go":
		return isReadOnlyGo(args)
	case "gh":
		return isReadOnlyGH(args)
	case "npm", "pnpm", "yarn", "bun":
		return isReadOnlyPackageInspect(args)
	case "node", "python", "python3", "cargo", "rustc", "swift", "java", "javac", "ruby", "php", "deno":
		return isVersionOnlyFlags(args)
	}
	return false
}

func isReadOnlyCD(args []string) bool {
	positional := 0
	afterDD := false
	for _, a := range args {
		if !afterDD && a == "--" {
			afterDD = true
			continue
		}
		if !afterDD && (a == "-L" || a == "-P") {
			continue
		}
		if !afterDD && strings.HasPrefix(a, "-") && a != "-" {
			return false
		}
		positional++
		if positional > 1 {
			return false
		}
	}
	return true
}

func isReadOnlyEnv(args []string) bool {
	for _, a := range args {
		if a == "-0" || a == "--null" {
			continue
		}
		return false
	}
	return true
}

func isReadOnlyCommandBuiltin(args []string) bool {
	if len(args) < 2 {
		return false
	}
	hasQuery := false
	for _, a := range args {
		if a == "-v" || a == "-V" {
			hasQuery = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			return false
		}
	}
	return hasQuery
}

func isReadOnlyFd(args []string) bool {
	for _, a := range args {
		switch {
		case a == "-x", a == "-X", a == "--exec", a == "--exec-batch",
			strings.HasPrefix(a, "--exec="), strings.HasPrefix(a, "--exec-batch="):
			return false
		}
	}
	return true
}

func isReadOnlyPackageInspect(args []string) bool {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--prefix" || a == "--dir" || a == "--cwd" || a == "-C" {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "--prefix=") || strings.HasPrefix(a, "--dir=") || strings.HasPrefix(a, "--cwd=") {
			i++
			continue
		}
		if a == "-v" || a == "--version" {
			return i+1 == len(args)
		}
		break
	}
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "ls", "list", "outdated", "view", "info", "why":
		return true
	}
	return false
}

func isVersionOnlyFlags(args []string) bool {
	if len(args) != 1 {
		return false
	}
	return args[0] == "--version" || args[0] == "-v" || args[0] == "-V"
}

func isEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

var dangerousEnvVars = map[string]bool{
	"PATH":                  true,
	"SHELL":                 true,
	"IFS":                   true,
	"LD_PRELOAD":            true,
	"LD_LIBRARY_PATH":       true,
	"DYLD_INSERT_LIBRARIES": true,
	"DYLD_LIBRARY_PATH":     true,
	"DYLD_FRAMEWORK_PATH":   true,
	"BASH_ENV":              true,
	"ENV":                   true,
	"SHELLOPTS":             true,
	"PS4":                   true,
	"GIT_SSH":               true,
	"GIT_SSH_COMMAND":       true,
	"GIT_EXEC_PATH":         true,
	"GIT_TEMPLATE_DIR":      true,
	"GIT_CONFIG_PARAMETERS": true,
	"GIT_CONFIG_COUNT":      true,
	"NODE_OPTIONS":          true,
	"NODE_PATH":             true,
	"PYTHONPATH":            true,
	"PYTHONSTARTUP":         true,
	"RUBYOPT":               true,
	"PERL5OPT":              true,
	"GOFLAGS":               true,
	"CC":                    true,
	"CXX":                   true,
	"MAKEFLAGS":             true,
	"HTTP_PROXY":            true,
	"HTTPS_PROXY":           true,
	"ALL_PROXY":             true,
	"NO_PROXY":              true,
}

func isDangerousEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	return dangerousEnvVars[strings.ToUpper(tok[:eq])]
}

func isReadOnlyFind(args []string) bool {
	for _, a := range args {
		switch a {
		case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls":
			return false
		}
	}
	return true
}

func isReadOnlyGit(args []string) bool {
	// Skip safe global git flags like `-C dir`, `--no-pager`, `-P`, `--git-dir=...`.
	// Reject `-c` / `--config-env` because arbitrary git config keys can execute external helpers.
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-c" || strings.HasPrefix(a, "-c=") || a == "--config-env" || strings.HasPrefix(a, "--config-env=") {
			return false
		}
		if a == "-C" || a == "--git-dir" || a == "--work-tree" {
			i += 2
			continue
		}
		if a == "--version" || a == "-v" {
			return i+1 == len(args)
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return false
	}
	sub := args[i]
	subArgs := args[i+1:]

	switch sub {
	case "status", "diff", "log", "show", "rev-parse", "ls-files", "ls-tree", "ls-remote",
		"describe", "shortlog", "blame", "grep", "merge-base", "rev-list", "cat-file", "reflog",
		"check-ignore", "count-objects", "for-each-ref", "name-rev", "show-ref", "version":
		// Reject `-o` / `--output` write flags
		for _, a := range subArgs {
			if a == "-o" || strings.HasPrefix(a, "--output") {
				return false
			}
		}
		return true
	case "stash":
		return len(subArgs) > 0 && (subArgs[0] == "list" || subArgs[0] == "show")
	case "worktree":
		return len(subArgs) > 0 && subArgs[0] == "list"
	case "submodule":
		return len(subArgs) > 0 && subArgs[0] == "status"
	case "branch":
		// Only allow listing branches, reject create/delete/rename/copy/move
		for _, a := range subArgs {
			switch a {
			case "-d", "-D", "-m", "-M", "-c", "-C", "--delete", "--move", "--copy", "-f", "--force", "--set-upstream-to", "--unset-upstream":
				return false
			}
			// Positional branch name without listing flag creates a branch!
			if !strings.HasPrefix(a, "-") {
				return false
			}
		}
		return true
	case "tag":
		if len(subArgs) == 0 {
			return true
		}
		hasListOrVerify := false
		for _, a := range subArgs {
			switch a {
			case "-d", "--delete", "-a", "--annotate", "-s", "--sign", "-u", "--local-user", "-f", "--force", "-m":
				return false
			case "-l", "--list", "-v", "--verify":
				hasListOrVerify = true
			}
		}
		return hasListOrVerify
	case "remote":
		if len(subArgs) == 0 {
			return true
		}
		return subArgs[0] == "-v" || subArgs[0] == "--verbose" || subArgs[0] == "show" || subArgs[0] == "get-url"
	case "config":
		hasRead := false
		for _, a := range subArgs {
			switch a {
			case "--unset", "--unset-all", "--add", "--replace-all", "--edit", "-e", "--rename-section", "--remove-section":
				return false
			case "--get", "--get-all", "--get-regexp", "--list", "-l":
				hasRead = true
			}
		}
		return hasRead
	}
	return false
}

func isReadOnlyGo(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "version", "list", "doc":
		return true
	case "env":
		for _, a := range args[1:] {
			if a == "-w" || a == "-u" { // go env -w/-u mutates config
				return false
			}
		}
		return true
	case "mod":
		return len(args) >= 2 && (args[1] == "graph" || args[1] == "why")
	}
	return false
}

func isReadOnlyGH(args []string) bool {
	if len(args) < 2 {
		return false
	}
	switch args[0] {
	case "pr", "issue", "run", "release", "repo":
		switch args[1] {
		case "list", "view", "status", "diff", "checks":
			return true
		}
	case "auth":
		return args[1] == "status"
	}
	return false
}

func detectSensitiveCredentialPath(cmd string) string {
	lower := strings.ToLower(cmd)
	sensitiveMarkers := []struct {
		substr string
		reason string
	}{
		{"~/.ssh", "References SSH directory (~/.ssh)"},
		{"/.ssh/", "References SSH directory (/.ssh/)"},
		{"~/.aws", "References AWS credentials (~/.aws)"},
		{"/.aws/", "References AWS credentials (/.aws/)"},
		{"~/.gnupg", "References GPG keyring (~/.gnupg)"},
		{"~/.kube", "References Kubernetes config (~/.kube)"},
		{"~/.netrc", "References ~/.netrc credentials"},
		{"/etc/shadow", "References system shadow file (/etc/shadow)"},
		{"/etc/sudoers", "References /etc/sudoers"},
		{"id_rsa", "References SSH private key (id_rsa)"},
		{"id_ed25519", "References SSH private key (id_ed25519)"},
	}
	for _, m := range sensitiveMarkers {
		if strings.Contains(lower, m.substr) {
			return m.reason
		}
	}
	return ""
}

// detectHighRiskBash flags deterministically dangerous shell invocations that must always
// show a warning and never be covered by a session prefix grant.
func detectHighRiskBash(cmd string) string {
	// 1. Sensitive credential/keychain paths & commands
	if reason := detectSensitiveCredentialPath(cmd); reason != "" {
		return reason
	}

	// Best-effort chain splitting even when metachars exist (split on unquoted ;, |, &&, ||, \n)
	segments := splitLooseSegments(cmd)
	hasRemoteFetch := false

	for _, seg := range segments {
		tokens, ok := tokenizeShellSegment(seg)
		if !ok || len(tokens) == 0 {
			continue
		}
		idx := 0
		for idx < len(tokens) && isEnvAssign(tokens[idx]) {
			if isDangerousEnvAssign(tokens[idx]) {
				return "Overrides sensitive loader or execution environment variable"
			}
			idx++
		}
		if idx >= len(tokens) {
			continue
		}
		bin := normalizeCommandBin(tokens[idx])
		args := tokens[idx+1:]

		if hasRemoteFetch && isShellOrCodeRunner(bin) {
			return "Pipes remote content directly into a shell or interpreter"
		}

		switch bin {
		case "curl", "wget":
			hasRemoteFetch = true
			if hasNetworkUploadFlag(bin, args) {
				return "Sends local data or performs a mutating HTTP request (" + bin + ")"
			}
		case "sudo", "su", "doas":
			return "Escalates privileges (" + bin + ")"
		case "shutdown", "reboot", "halt", "poweroff":
			return "Controls system power state (" + bin + ")"
		case "launchctl", "systemctl":
			return "Modifies system services (" + bin + ")"
		case "mkfs", "wipefs", "shred":
			return "Performs destructive disk or file wiping (" + bin + ")"
		case "diskutil":
			for _, a := range args {
				if strings.HasPrefix(strings.ToLower(a), "erase") {
					return "Erases a disk or volume (diskutil)"
				}
			}
		case "dd":
			for _, a := range args {
				if strings.HasPrefix(a, "of=/dev/") {
					return "Writes directly to a raw device (dd)"
				}
			}
		case "security":
			if len(args) > 0 {
				sub := strings.ToLower(args[0])
				if strings.Contains(sub, "password") || strings.Contains(sub, "keychain") {
					return "Accesses macOS Keychain credentials (security " + args[0] + ")"
				}
			}
		case "eval":
			return "Executes dynamic shell code (eval)"
		case "osascript":
			return "Executes AppleScript automation (osascript)"
		case "sh", "bash", "zsh", "dash", "fish", "ksh":
			for _, a := range args {
				if a == "-c" || a == "-lc" || a == "-ic" {
					return "Executes an inline shell command string (" + bin + " " + a + ")"
				}
			}
		case "python", "python3":
			for _, a := range args {
				if a == "-c" {
					return "Executes inline Python code (" + bin + " -c)"
				}
			}
		case "node", "perl", "ruby", "php":
			for _, a := range args {
				if a == "-e" || a == "--eval" || a == "-r" {
					return "Executes inline script code (" + bin + " " + a + ")"
				}
			}
		case "rm":
			if reason := detectHighRiskRM(args); reason != "" {
				return reason
			}
		case "chmod":
			for _, a := range args {
				if a == "777" || a == "0777" || a == "a+rwx" {
					return "Sets world-writable permissions (chmod " + a + ")"
				}
			}
		case "git":
			if reason := detectHighRiskGit(args); reason != "" {
				return reason
			}
		}
		if strings.HasPrefix(bin, "mkfs.") {
			return "Formats a filesystem (" + bin + ")"
		}
	}
	return ""
}

func splitLooseSegments(s string) []string {
	var segments []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		seg := strings.TrimSpace(cur.String())
		if seg != "" {
			segments = append(segments, seg)
		}
		cur.Reset()
	}

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '\n' || ch == '\r' {
				flush()
				continue
			}
			if ch == '|' {
				if i+1 < len(s) && s[i+1] == '|' {
					i++
				}
				flush()
				continue
			}
			if ch == '&' && i+1 < len(s) && s[i+1] == '&' {
				i++
				flush()
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return segments
}

func isShellOrCodeRunner(bin string) bool {
	switch bin {
	case "sh", "bash", "zsh", "dash", "fish", "ksh", "python", "python3", "perl", "ruby", "node", "php", "eval", "source":
		return true
	}
	return false
}

func hasNetworkUploadFlag(bin string, args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-d", a == "--data", a == "--data-raw", a == "--data-binary", a == "--data-urlencode", a == "--json",
			strings.HasPrefix(a, "--data="), strings.HasPrefix(a, "--data-raw="), strings.HasPrefix(a, "--data-binary="),
			a == "-F", a == "--form", strings.HasPrefix(a, "--form="),
			a == "-T", a == "--upload-file", strings.HasPrefix(a, "--upload-file="),
			a == "--post-data", a == "--post-file", strings.HasPrefix(a, "--post-data="), strings.HasPrefix(a, "--post-file="):
			return true
		case (a == "-X" || a == "--request") && i+1 < len(args):
			method := strings.ToUpper(args[i+1])
			if method == "POST" || method == "PUT" || method == "PATCH" || method == "DELETE" {
				return true
			}
		case bin == "curl" && (strings.HasPrefix(a, "-XPOST") || strings.HasPrefix(a, "-XPUT") || strings.HasPrefix(a, "-XPATCH") || strings.HasPrefix(a, "-XDELETE")):
			return true
		}
	}
	return false
}

func detectHighRiskRM(args []string) string {
	recursive := false
	force := false
	var targets []string
	afterDD := false
	for _, a := range args {
		if !afterDD && a == "--" {
			afterDD = true
			continue
		}
		if !afterDD && strings.HasPrefix(a, "-") {
			if a == "--recursive" {
				recursive = true
				continue
			}
			if a == "--force" {
				force = true
				continue
			}
			if !strings.HasPrefix(a, "--") {
				if strings.ContainsAny(a[1:], "rR") {
					recursive = true
				}
				if strings.Contains(a[1:], "f") {
					force = true
				}
			}
			continue
		}
		targets = append(targets, a)
	}
	if !recursive {
		return ""
	}
	for _, t := range targets {
		clean := strings.TrimSpace(t)
		switch clean {
		case "/", "/*", "~", "~/", "$HOME", "$HOME/", "..", "../", ".":
			return "Destructive recursive delete targeting " + clean
		}
		if strings.HasPrefix(clean, "/System") || strings.HasPrefix(clean, "/Users") || strings.HasPrefix(clean, "/etc") || strings.HasPrefix(clean, "/usr") || strings.HasPrefix(clean, "/var") || strings.HasPrefix(clean, "/bin") || strings.HasPrefix(clean, "/sbin") {
			return "Destructive recursive delete targeting system/user root (" + clean + ")"
		}
	}
	if recursive && force {
		for _, t := range targets {
			if strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~") || strings.HasPrefix(t, "..") {
				return "Recursive force delete outside relative workspace (" + t + ")"
			}
		}
	}
	return ""
}

func detectHighRiskGit(args []string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "-c" || a == "--config-env" {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return ""
	}
	sub := args[i]
	subArgs := args[i+1:]

	switch sub {
	case "push":
		for _, a := range subArgs {
			if a == "-f" || a == "--force" || a == "--force-with-lease" || strings.HasPrefix(a, "--force-with-lease=") || a == "--mirror" {
				return "Force-pushes or mirrors git history (git push " + a + ")"
			}
		}
	case "reset":
		for _, a := range subArgs {
			if a == "--hard" {
				return "Discards uncommitted changes irreversibly (git reset --hard)"
			}
		}
	case "clean":
		for _, a := range subArgs {
			if a == "--force" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a[1:], "f")) {
				return "Deletes untracked files irreversibly (git clean " + a + ")"
			}
		}
	case "branch":
		for _, a := range subArgs {
			if a == "-D" {
				return "Force-deletes a git branch (git branch -D)"
			}
		}
	case "checkout":
		for _, a := range subArgs {
			if a == "." || a == "--force" || a == "-f" {
				return "Overwrites working tree files (git checkout " + a + ")"
			}
		}
	case "restore":
		for _, a := range subArgs {
			if a == "." {
				return "Discards working tree changes across directory (git restore .)"
			}
		}
	}
	return ""
}

var nonGrantableBins = map[string]bool{
	"sh":        true,
	"bash":      true,
	"zsh":       true,
	"fish":      true,
	"dash":      true,
	"ksh":       true,
	"csh":       true,
	"tcsh":      true,
	"eval":      true,
	"exec":      true,
	"source":    true,
	".":         true,
	"sudo":      true,
	"su":        true,
	"doas":      true,
	"env":       true,
	"xargs":     true,
	"nohup":     true,
	"timeout":   true,
	"time":      true,
	"watch":     true,
	"nice":      true,
	"ssh":       true,
	"scp":       true,
	"sftp":      true,
	"rsync":     true,
	"nc":        true,
	"netcat":    true,
	"socat":     true,
	"telnet":    true,
	"curl":      true,
	"wget":      true,
	"rm":        true,
	"rmdir":     true,
	"chmod":     true,
	"chown":     true,
	"chgrp":     true,
	"kill":      true,
	"pkill":     true,
	"killall":   true,
	"dd":        true,
	"mkfs":      true,
	"mount":     true,
	"umount":    true,
	"crontab":   true,
	"launchctl": true,
	"systemctl": true,
	"osascript": true,
	"open":      true,
	"pbcopy":    true,
	"security":  true,
	"awk":       true,
	"sed":       true,
	"perl":      true,
	"ruby":      true,
	"php":       true,
	"lua":       true,
	"node":      true,
	"command":   true,
	"tee":       true,
	"ln":        true,
}

var safePythonModules = map[string]bool{
	"pytest":     true,
	"unittest":   true,
	"mypy":       true,
	"ruff":       true,
	"black":      true,
	"flake8":     true,
	"isort":      true,
	"pylint":     true,
	"compileall": true,
	"py_compile": true,
}

func extractGrantableSegmentPrefix(rawBin, bin string, args []string, curDir, root string) string {
	// Reject local/relative arbitrary scripts unless it's a recognized wrapper like ./gradlew.
	if strings.Contains(rawBin, "/") && !strings.HasPrefix(rawBin, "/") {
		if bin != "gradlew" && bin != "mvnw" {
			return ""
		}
		resolved := canonicalPolicyPath(ResolvePath(curDir, rawBin))
		if !isWithinPolicyDir(resolved, root) {
			return ""
		}
	}

	if nonGrantableBins[bin] {
		return ""
	}

	switch bin {
	case "python", "python3":
		// Only allow `python -m <safe_module>` (e.g. pytest, unittest, mypy, ruff).
		if len(args) >= 2 && args[0] == "-m" && safePythonModules[args[1]] {
			return bin + " -m " + args[1]
		}
		return ""

	case "deno":
		if len(args) == 0 {
			return ""
		}
		switch args[0] {
		case "test", "check", "lint", "fmt", "bench", "doc":
			return "deno " + args[0]
		}
		return ""

	case "go":
		if len(args) == 0 {
			return ""
		}
		for _, a := range args[1:] {
			if a == "-exec" || strings.HasPrefix(a, "-exec=") ||
				a == "-toolexec" || strings.HasPrefix(a, "-toolexec=") ||
				a == "-overlay" || strings.HasPrefix(a, "-overlay=") {
				return ""
			}
		}
		switch args[0] {
		case "test", "build", "vet", "fmt", "fix", "work":
			return "go " + args[0]
		case "mod":
			if len(args) >= 2 {
				switch args[1] {
				case "tidy", "verify", "download", "vendor":
					return "go mod " + args[1]
				}
			}
		}
		return ""

	case "git":
		return extractGitGrantPrefix(args, curDir, root)

	case "npm", "pnpm", "yarn", "bun":
		return extractJSPkgGrantPrefix(bin, args, curDir, root)

	case "npx", "bunx":
		return extractNpxGrantPrefix(bin, args)

	case "cargo":
		return extractCargoGrantPrefix(args, curDir, root)

	case "make":
		return extractMakeGrantPrefix(args, curDir, root)

	case "uv":
		if len(args) >= 2 && args[0] == "run" {
			tool := normalizeCommandBin(args[1])
			if tool != "" && !strings.HasPrefix(tool, "-") && !nonGrantableBins[tool] && tool != "python" && tool != "python3" {
				return "uv run " + tool
			}
		}
		if len(args) >= 1 && (args[0] == "sync" || args[0] == "lock") {
			return "uv " + args[0]
		}
		return ""

	case "mkdir", "touch", "cp", "mv":
		if !allPathArgsWithinWorkspace(args, curDir, root) {
			return ""
		}
		return bin

	case "pytest", "vitest", "jest", "mocha", "eslint", "prettier", "tsc", "biome",
		"ruff", "mypy", "flake8", "black", "isort", "golangci-lint", "gofmt", "goimports",
		"rustfmt", "xcodebuild", "swiftlint", "gradlew", "gradle", "mvnw", "mvn":
		return bin

	case "swift", "dotnet", "flutter", "dart", "zig", "mix", "just", "buf", "turbo", "nx":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return ""
		}
		sub := args[0]
		switch sub {
		case "test", "build", "check", "lint", "fmt", "format", "analyze", "vet", "compile", "typecheck", "generate", "clean":
			return bin + " " + sub
		}
		return ""
	}

	return ""
}

func extractGitGrantPrefix(args []string, curDir, root string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-c" || strings.HasPrefix(a, "-c=") || a == "--config-env" || strings.HasPrefix(a, "--config-env=") {
			return ""
		}
		if a == "-C" && i+1 < len(args) {
			target := canonicalPolicyPath(ResolvePath(curDir, args[i+1]))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			curDir = target
			i += 2
			continue
		}
		if a == "--git-dir" || a == "--work-tree" {
			if i+1 >= len(args) {
				return ""
			}
			target := canonicalPolicyPath(ResolvePath(curDir, args[i+1]))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return ""
	}
	sub := args[i]
	for _, a := range args[i+1:] {
		if a == "--upload-pack" || strings.HasPrefix(a, "--upload-pack=") ||
			a == "--receive-pack" || strings.HasPrefix(a, "--receive-pack=") ||
			a == "--exec" || strings.HasPrefix(a, "--exec=") ||
			a == "-x" {
			return ""
		}
	}
	// Only grant routine local/non-destructive git subcommands (push, reset, clean, remote, config stay one-shot).
	switch sub {
	case "add", "commit", "checkout", "switch", "branch", "stash", "fetch", "pull", "merge", "rebase", "cherry-pick", "tag", "mv", "rm", "restore":
		return "git " + sub
	}
	return ""
}

func extractJSPkgGrantPrefix(bin string, args []string, curDir, root string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if (a == "--prefix" || a == "--dir" || a == "--cwd" || a == "-C") && i+1 < len(args) {
			target := canonicalPolicyPath(ResolvePath(curDir, args[i+1]))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i += 2
			continue
		}
		if val, ok := cutFlagValue(a, "--prefix=", "--dir=", "--cwd="); ok {
			target := canonicalPolicyPath(ResolvePath(curDir, val))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i++
			continue
		}
		if a == "--silent" || a == "-s" || a == "--if-present" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			return ""
		}
		break
	}
	if i >= len(args) {
		return ""
	}
	sub := args[i]
	for _, a := range args[i+1:] {
		if a == "--script-shell" || strings.HasPrefix(a, "--script-shell=") ||
			a == "--shell" || strings.HasPrefix(a, "--shell=") {
			return ""
		}
	}
	switch sub {
	case "test", "build", "lint", "typecheck", "check", "format", "audit", "ci":
		return bin + " " + sub
	case "run", "run-script":
		if i+1 >= len(args) {
			return ""
		}
		script := args[i+1]
		if script == "" || strings.HasPrefix(script, "-") || isSensitiveScriptName(script) {
			return ""
		}
		return bin + " run " + script
	case "exec":
		if i+1 >= len(args) {
			return ""
		}
		tool := normalizeCommandBin(args[i+1])
		if tool == "" || strings.HasPrefix(tool, "-") || nonGrantableBins[tool] {
			return ""
		}
		return bin + " exec " + tool
	}
	return ""
}

func extractNpxGrantPrefix(bin string, args []string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--no-install" || a == "--no" || a == "-y" || a == "--yes" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			return ""
		}
		break
	}
	if i >= len(args) {
		return ""
	}
	tool := args[i]
	if tool == "" || strings.Contains(tool, "/") || nonGrantableBins[tool] || tool == "python" || tool == "python3" {
		return ""
	}
	return bin + " " + tool
}

func extractCargoGrantPrefix(args []string, curDir, root string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--manifest-path" && i+1 < len(args) {
			target := canonicalPolicyPath(ResolvePath(curDir, args[i+1]))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i += 2
			continue
		}
		if val, ok := cutFlagValue(a, "--manifest-path="); ok {
			target := canonicalPolicyPath(ResolvePath(curDir, val))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return ""
	}
	switch args[i] {
	case "test", "build", "check", "clippy", "fmt", "doc", "bench":
		return "cargo " + args[i]
	}
	return ""
}

func extractMakeGrantPrefix(args []string, curDir, root string) string {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" && i+1 < len(args) {
			target := canonicalPolicyPath(ResolvePath(curDir, args[i+1]))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i += 2
			continue
		}
		if a == "-f" && i+1 < len(args) {
			target := canonicalPolicyPath(ResolvePath(curDir, args[i+1]))
			if !isWithinPolicyDir(target, root) {
				return ""
			}
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		if isEnvAssign(a) {
			if isDangerousEnvAssign(a) {
				return ""
			}
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return "make"
	}
	target := args[i]
	if isSensitiveScriptName(target) {
		return ""
	}
	return "make " + target
}

func isSensitiveScriptName(name string) bool {
	low := strings.ToLower(name)
	for _, bad := range []string{"deploy", "publish", "release", "destroy", "drop", "reset", "migrate-prod", "prod"} {
		if low == bad || strings.Contains(low, bad) {
			return true
		}
	}
	return false
}

func cutFlagValue(arg string, prefixes ...string) (string, bool) {
	for _, p := range prefixes {
		if strings.HasPrefix(arg, p) {
			return strings.TrimPrefix(arg, p), true
		}
	}
	return "", false
}

func resolveWorkspaceCD(args []string, curDir, root string) (string, bool) {
	var target string
	afterDD := false
	for _, a := range args {
		if !afterDD && a == "--" {
			afterDD = true
			continue
		}
		if !afterDD && (a == "-L" || a == "-P") {
			continue
		}
		if !afterDD && strings.HasPrefix(a, "-") {
			return "", false
		}
		if target != "" {
			return "", false
		}
		target = a
	}
	if target == "" || strings.HasPrefix(target, "~") || strings.Contains(target, "$") {
		return "", false
	}
	resolved := canonicalPolicyPath(ResolvePath(curDir, target))
	if !isWithinPolicyDir(resolved, root) {
		return "", false
	}
	return resolved, true
}

func allPathArgsWithinWorkspace(args []string, curDir, root string) bool {
	count := 0
	afterDD := false
	for _, a := range args {
		if !afterDD && a == "--" {
			afterDD = true
			continue
		}
		if !afterDD && strings.HasPrefix(a, "-") {
			continue
		}
		if strings.HasPrefix(a, "~") || strings.Contains(a, "$") {
			return false
		}
		resolved := canonicalPolicyPath(ResolvePath(curDir, a))
		if !isWithinPolicyDir(resolved, root) {
			return false
		}
		count++
	}
	return count > 0
}

func canonicalPolicyPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	cur, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	var tail string
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return ""
			}
			return filepath.Join(resolved, tail)
		} else if !os.IsNotExist(err) {
			return ""
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

func isWithinPolicyDir(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
