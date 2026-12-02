package config

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/osbits/gorgany/v2/log"
	"github.com/spf13/viper"
)

// SecurityRelevantKeys are config keys whose unresolved placeholder must stop the
// boot rather than quietly degrade.
//
// A missing JWT secret means tokens signed with an empty key; a missing
// secure-cookie flag used to mean a session cookie shipped without Secure. Neither
// should first be discovered in production.
var SecurityRelevantKeys = []string{
	"auth.jwt.secret",
	"auth.session.cookie.secure",
}

// KeysWithoutSecureFallback are the security-relevant keys for which "remove the
// placeholder" is not a repair.
//
// The distinction is not pedantic. auth.session.cookie.secure genuinely does fall back to
// a secure value — auth.CookieConfig defaults it to true — so telling an operator to drop
// the placeholder is sound advice for that key. There is no such thing as a default
// signing key: dropping the placeholder for auth.jwt.secret leaves an empty HMAC key,
// which signs and verifies tokens perfectly happily, so anyone can mint one naming any
// user and role. The error message used to give the removal advice for every key in
// SecurityRelevantKeys, which meant an operator who followed the framework's own
// instructions converted a caught boot failure into a silent authentication bypass.
var KeysWithoutSecureFallback = []string{
	"auth.jwt.secret",
}

// secretKeyPatterns are the datasource credentials whose unresolved placeholder must stop
// the boot. A `*` stands for exactly one key segment, the datasource's name, because a
// credential lives under whichever `databases.<name>` entry uses it — which is also why they
// cannot join SecurityRelevantKeys, whose entries are exact keys and which is exported, so a
// pattern syntax there would change what every reader of it has to understand.
//
// None of them has a fallback, and a blanked one is worse than a missing one: the empty
// string is itself meaningful to the engine that reads it. An empty client_secret reads as
// "no secret configured", so the sign-in rules report a missing credential rather than the
// variable nobody set; an empty certificate_password reads as "this certificate is not
// encrypted", so the failure is a decoding error about the certificate file. Either way the
// operator is sent looking in the wrong place, and with lazy_connect the error arrives on the
// first request in production instead of at deploy. The boot is the one point where the cause
// is still known, so it stops there.
//
// databases.<name>.password is deliberately not among them. A blank password is an ordinary
// sign-in failure that names the login, and a database that accepts an empty password for it
// is misconfigured whatever the framework does, so it keeps the blank-and-warn behaviour every
// other key has.
var secretKeyPatterns = []string{
	"databases.*.auth.client_secret",
	"databases.*.auth.certificate_password",
}

const (
	// JwtSecretKey holds the HMAC key this app's tokens are signed and verified with.
	JwtSecretKey = "auth.jwt.secret"

	// jwtSectionPrefix is the section whose presence means the app intends to use JWT.
	jwtSectionPrefix = "auth.jwt."
)

// JwtIsConfigured answers "does this application use JWT".
//
// The answer has to come from the configuration, because nothing else can give it: the JWT
// auth strategy is registered for every app whether or not it is wanted, and whether an app
// mounts JwtMiddleware is not knowable from here. So the rule is: an app whose configuration
// declares any auth.jwt key has asked for token authentication and must configure it
// properly, and an app that declares none has not, and is not made to invent a signing
// secret in order to boot.
//
// The second half is only safe because every JWT entry point refuses an unusable key at the
// point of use — auth.JwtService's sign and verify paths, JwtMiddleware, and above all
// JwtAuthStrategy.IsRequestMadeWithStrategy, which is how an app that never configured JWT
// could otherwise be dragged into authenticating a bearer token the caller signed
// themselves.
func JwtIsConfigured() bool {
	for _, key := range viper.AllKeys() {
		if strings.HasPrefix(strings.ToLower(key), jwtSectionPrefix) {
			return true
		}
	}
	return false
}

// registerJwtSecretPlaceholder makes an absent JWT secret visible to the resolver.
//
// ResolveEnvPlaceholders can only examine keys viper.AllKeys() returns, and a key that
// appears nowhere in the config file is not among them — so a config with no
// auth.jwt.secret line never reached the security-relevant guard at all, and the app booted
// signing tokens with an empty key. AllKeys() *does* include keys registered with
// SetDefault, so registering the documented placeholder as the default routes the
// absent-key case into the same guard as an unset variable, and lets an app that keeps the
// secret purely in the environment work with no config line at all.
//
// It is registered only for an app whose config declares the auth.jwt section; see
// JwtIsConfigured for that rule and why a session-only app is safe without a secret.
func registerJwtSecretPlaceholder() {
	sectionDeclared := false
	for _, key := range viper.AllKeys() {
		lowered := strings.ToLower(key)
		if lowered == JwtSecretKey {
			// Declared, including as a YAML null or an empty string. Those are values the
			// app chose, and the JWT boot validation names them precisely; a placeholder
			// default here would report them as an unset environment variable the operator
			// never mentioned.
			return
		}
		if strings.HasPrefix(lowered, jwtSectionPrefix) {
			sectionDeclared = true
		}
	}

	if !sectionDeclared {
		return
	}

	viper.SetDefault(JwtSecretKey, "${JWT_SECRET}")
}

// placeholder is a config value that names an environment variable: `${VAR}`, or
// `${VAR:-default}` when the variable is optional.
type placeholder struct {
	// name is the variable.
	name string
	// fallback is the text after `:-`, which may be empty, and hasFallback says whether the
	// value had a `:-` at all: `${VAR:-}` has an empty fallback, and `${VAR}` has none.
	fallback    string
	hasFallback bool
}

// String renders the placeholder for a message, without its fallback: on a key that must not
// have one, the fallback may be the secret somebody wrote into the config file.
func (p placeholder) String() string {
	if p.hasFallback {
		return "${" + p.name + ":-...}"
	}
	return "${" + p.name + "}"
}

// envPlaceholder reports the placeholder a config value is, if it is one.
//
// A placeholder is the whole value, as it always was. The name ends at the first `:-`, and
// everything from there to the closing brace is the fallback, so a fallback may itself hold
// `:-` or a brace. It is taken as written: a `${OTHER}` inside it is not resolved.
func envPlaceholder(value string) (placeholder, bool) {
	if !strings.HasPrefix(value, "${") || !strings.HasSuffix(value, "}") {
		return placeholder{}, false
	}
	found := placeholder{name: strings.TrimSuffix(strings.TrimPrefix(value, "${"), "}")}
	if name, fallback, ok := strings.Cut(found.name, ":-"); ok {
		found = placeholder{name: name, fallback: fallback, hasFallback: true}
	}
	if found.name == "" {
		return placeholder{}, false
	}
	return found, true
}

// Parse merges the given config files and resolves `${VAR}` placeholders from the
// environment.
//
// Two defects were fixed here, one security-relevant.
//
// It used os.Getenv, which cannot tell "unset" from "set to empty", and wrote the
// result with viper.Set — viper's *override* layer, the highest precedence there is.
// A placeholder for a missing variable therefore produced a key that was present,
// empty, and unbeatable by any default. That defeated the secure-cookie guard added
// in T3.6: with the documented `secure: ${SESSION_COOKIE_SECURE}` and the variable
// unset — a fresh checkout, a CI runner, a container missing one env line —
// viper.IsSet returned true, the secure-by-default branch was skipped, GetBool("")
// returned false, and the session cookie shipped without Secure. The one guard added
// to keep cookies safe by default failed open, along the exact path the config sample
// tells people to use.
//
// The else branch also rewrote every untouched key through the override layer, so
// afterwards viper.IsSet was true for every key in config.yaml and viper.SetDefault
// was inert for all of them — a trap for every default added from then on.
//
// Now: untouched keys are never rewritten, a security-relevant key or datasource credential
// whose placeholder cannot be resolved stops the boot, and any other unresolved placeholder
// is blanked.
//
// Blanking, rather than leaving the literal in place, is a correction to the first fix
// (F5). "Leave the key alone so its default applies" cannot work — every key
// viper.AllKeys() reaches is already in viper's *config* layer, which outranks SetDefault,
// so the key stays set whatever this function does. That left the realistic choice between
// an empty string and a literal `${VAR}`, and only one of those is a value a consumer
// accepts: an unresolved `auth.session.cookie.domain` became `Domain: "${COOKIE_DOMAIN}"`,
// an invalid cookie attribute, so the browser dropped Set-Cookie and login failed silently.
// See KeepUnresolvedLiterals for the opt-out.
//
// An explicitly-empty variable (`FOO=` in the environment) is a real value of "",
// because an empty string is legitimate for some keys — a blank cookie domain, for
// instance. It is indistinguishable from the blanked case in the config, but not in the
// log: only an absent variable warns.
//
// `${VAR:-default}` marks a variable as optional (v2.7.0). It resolves to the default when
// the variable is unset or empty, as it does in a shell, and it never warns: a key whose
// absence is ordinary — a feature flag, a test hook, a tuning knob — used to log a warning at
// every boot, which taught operators to skip the warnings, or it was read with os.Getenv
// instead and left the config file. `${VAR:-}` is the same with an empty default. A
// security-relevant key or datasource credential written that way stops the boot, whether or
// not the variable is set: the default would be a secret, or a weakened setting, shared by
// every deployment that forgot the variable.
func Parse(files ...string) error {
	return ParseWithOptions(files, nil)
}

// ParseWithOptions is Parse with control over unresolved placeholders, for an app that
// loads its own config and wants KeepUnresolvedLiterals.
func ParseWithOptions(files []string, opts []ResolveOption) error {
	for _, file := range files {
		dir, fileName := parsePath(file)
		viper.AddConfigPath(dir)
		viper.SetConfigName(fileName)
		err := viper.MergeInConfig()
		if err != nil {
			return err
		}
	}

	return ResolveEnvPlaceholders(opts...)
}

// ResolveOption adjusts what ResolveEnvPlaceholders does with an unresolved placeholder.
type ResolveOption func(*resolveOptions)

type resolveOptions struct {
	keepUnresolvedLiterals bool
}

// KeepUnresolvedLiterals leaves an unresolved `${VAR}` in place as the literal string
// instead of blanking it.
//
// The default is to blank, because the literal is a value nothing accepts: an unresolved
// `auth.session.cookie.domain` becomes `Domain: "${COOKIE_DOMAIN}"`, which is an invalid
// cookie attribute, so the browser drops Set-Cookie and login fails with no error anywhere
// — the same class of silent failure the secure-cookie work set out to eliminate. An app
// carrying ten optional placeholders had ten of these.
//
// Use this when the literal genuinely aids diagnosis and an empty value would not — a
// database host is the case, since a connection error naming ${DB_HOST} beats one naming
// the empty string. Note that the warning already names every unresolved key either way,
// so the diagnostic argument is weaker than it looks.
func KeepUnresolvedLiterals() ResolveOption {
	return func(o *resolveOptions) { o.keepUnresolvedLiterals = true }
}

// ResolveEnvPlaceholders substitutes `${VAR}` and `${VAR:-default}` values in the loaded
// config.
//
// An unresolved `${VAR}` is blanked by default; see KeepUnresolvedLiterals. A
// security-relevant key (SecurityRelevantKeys) or a datasource credential
// (databases.<name>.auth.client_secret and .certificate_password) whose placeholder cannot
// be resolved stops the boot either way, and so does one written with a default.
//
// `${VAR:-default}` takes the default when the variable is unset or empty, without a warning;
// see Parse.
//
// It also registers the JWT secret's placeholder default before it looks at anything, which
// is how an auth.jwt.secret that appears nowhere in the config file becomes visible to the
// guard at all; see registerJwtSecretPlaceholder.
//
// Exported so a test, or an app that loads config its own way, can apply the same
// semantics. An app that substitutes placeholders itself should call this instead: a local
// `viper.Set` loop reintroduces the sibling-wipe described below, and the symptom is a boot
// panic naming an unrelated key.
func ResolveEnvPlaceholders(opts ...ResolveOption) error {
	options := resolveOptions{}
	for _, opt := range opts {
		opt(&options)
	}

	registerJwtSecretPlaceholder()

	unresolved := make(map[string]string)
	var unresolvedSecurityKeys []string
	var unresolvedWithoutFallback []string
	var unresolvedSecrets []string
	var defaulted []string

	// Substitutions are collected and applied together through MergeConfigMap rather
	// than written one at a time with viper.Set. viper.Set writes the *override* layer,
	// and a map fetch resolves against the highest layer that holds the key without
	// deep-merging the ones below: after Set("databases.default.host", ...),
	// GetStringMap("databases") returns {"default": {"host": ...}} and every sibling —
	// driver, log, properties — is gone.
	//
	// That is not hypothetical. It is exactly how the e2e fixture app failed to boot
	// with "datasource config: 'driver' is required" once this function stopped
	// promoting *every* key: the old else branch rewrote untouched keys too, which
	// happened to keep the override subtree complete and hid the hazard.
	//
	// MergeConfigMap deep-merges into the *config* layer, so siblings survive, defaults
	// still apply to keys absent from the file, and IsSet keeps its file-based meaning.
	substitutions := make(map[string]any)

	for _, key := range viper.AllKeys() {
		value, isString := viper.Get(key).(string)
		if !isString {
			// Not a string, so not a placeholder. Leave it exactly where it is:
			// rewriting would promote it into the override layer.
			continue
		}

		found, isPlaceholder := envPlaceholder(value)
		if !isPlaceholder {
			continue
		}
		name := found.name

		resolved, present := os.LookupEnv(name)
		if found.hasFallback {
			if isSecurityRelevant(key) || isSecretKey(key) {
				// Refused even when the variable is set, so it is found on a developer's
				// machine and not in the one environment that lacks the variable. Not
				// substituted, as an unresolved one is not.
				defaulted = append(defaulted, fmt.Sprintf("%s (%s)", key, found))
				continue
			}
			if !present || resolved == "" {
				resolved = found.fallback
			}
			setNested(substitutions, key, resolved)
			continue
		}
		if !present {
			unresolved[key] = name
			if isSecurityRelevant(key) {
				unresolvedSecurityKeys = append(unresolvedSecurityKeys,
					fmt.Sprintf("%s (${%s})", key, name))
				if hasNoSecureFallback(key) {
					unresolvedWithoutFallback = append(unresolvedWithoutFallback, key)
				}
				// Do not substitute a security-relevant key at all: the boot is about to
				// fail, and writing anything would matter only if a caller ignored the
				// error.
				continue
			}
			if isSecretKey(key) {
				// Not substituted either, for the same reason.
				unresolvedSecrets = append(unresolvedSecrets, fmt.Sprintf("%s (${%s})", key, name))
				continue
			}

			if options.keepUnresolvedLiterals {
				continue
			}

			// Blank it. The key cannot be *unset* — every key AllKeys() returns is
			// already in viper's config layer, which outranks SetDefault — so the
			// realistic choice is between an empty string and a literal `${VAR}`, and
			// only one of those is a value any consumer accepts.
			setNested(substitutions, key, "")
			continue
		}

		setNested(substitutions, key, resolved)
	}

	if len(substitutions) > 0 {
		if err := viper.MergeConfigMap(substitutions); err != nil {
			return fmt.Errorf("config: could not apply environment substitutions: %w", err)
		}
	}

	// Both kinds are reported in one error, so an operator missing a signing key and a
	// datasource secret learns about both from one failed deploy rather than two.
	var failures []string
	if len(defaulted) > 0 {
		sort.Strings(defaulted)
		failures = append(failures, defaultedKeyFailureAdvice(defaulted))
	}
	if len(unresolvedSecurityKeys) > 0 {
		sort.Strings(unresolvedSecurityKeys)
		failures = append(failures, securityKeyFailureAdvice(
			unresolvedSecurityKeys, unresolvedWithoutFallback))
	}
	if len(unresolvedSecrets) > 0 {
		sort.Strings(unresolvedSecrets)
		failures = append(failures, secretKeyFailureAdvice(unresolvedSecrets))
	}
	if len(failures) > 0 {
		return fmt.Errorf("config: %s", strings.Join(failures, "; "))
	}

	// The message used to say "leaving the key unset so its default applies". Neither
	// clause was true, and its own test conceded as much: every key AllKeys() reaches is
	// in viper's config layer, which outranks SetDefault, so the key stays set and no
	// default ever applies. Saying what actually happens matters because the reader is
	// deciding whether they still need to set the variable.
	outcome := "using an empty value instead"
	if options.keepUnresolvedLiterals {
		outcome = "leaving the literal in place, so the key reads back as the placeholder " +
			"text rather than a usable value"
	}

	for _, key := range sortedKeys(unresolved) {
		log.Log().Warnf(
			"config: %s references ${%s}, which is not set; %s. The key stays present, so a "+
				"SetDefault for it will not apply — set the variable, or remove the "+
				"placeholder to fall back to the framework default.",
			key, unresolved[key], outcome)
	}

	return nil
}

// setNested writes value at a dotted key path, creating the intervening maps.
//
// The path segments come from viper.AllKeys(), which lowercases them, so they line up
// with what MergeConfigMap expects.
func setNested(root map[string]any, dottedKey string, value any) {
	segments := strings.Split(dottedKey, ".")

	current := root
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment].(map[string]any)
		if !ok {
			next = make(map[string]any)
			current[segment] = next
		}
		current = next
	}

	current[segments[len(segments)-1]] = value
}

// isSecurityRelevant reports whether an unresolved placeholder for this key should
// stop the boot.
func isSecurityRelevant(key string) bool {
	for _, secure := range SecurityRelevantKeys {
		if strings.EqualFold(key, secure) {
			return true
		}
	}
	return false
}

// isSecretKey reports whether key is a datasource credential matched by secretKeyPatterns.
//
// Each `*` matches exactly one segment, and every other segment must match whole, ignoring
// case as isSecurityRelevant does. Anything looser would reach keys the framework does not
// read: a suffix test would stop the boot over an app's own integrations.crm.auth.client_secret,
// whose owner may well read a blank as "integration switched off".
func isSecretKey(key string) bool {
	segments := strings.Split(key, ".")

	for _, pattern := range secretKeyPatterns {
		if segmentsMatch(strings.Split(pattern, "."), segments) {
			return true
		}
	}
	return false
}

func segmentsMatch(pattern, segments []string) bool {
	if len(pattern) != len(segments) {
		return false
	}
	for i, want := range pattern {
		if want == "*" {
			if segments[i] == "" {
				return false
			}
			continue
		}
		if !strings.EqualFold(want, segments[i]) {
			return false
		}
	}
	return true
}

// hasNoSecureFallback reports whether "remove the placeholder" would leave this key in an
// unsafe state rather than on a safe default. See KeysWithoutSecureFallback.
func hasNoSecureFallback(key string) bool {
	for _, unsafe := range KeysWithoutSecureFallback {
		if strings.EqualFold(key, unsafe) {
			return true
		}
	}
	return false
}

// securityKeyFailureAdvice builds the boot error, giving each group of keys advice that is
// actually true for it.
//
// The single message this replaces ended "or remove the placeholder so the framework's
// secure default applies", which was correct for the secure-cookie flag and actively
// dangerous for the signing key: an operator who followed it turned a boot that failed
// loudly into a server that accepted forged tokens.
func securityKeyFailureAdvice(described []string, withoutFallback []string) string {
	message := fmt.Sprintf(
		"security-relevant key(s) reference environment variables that are not set: %s. "+
			"An unset placeholder must never silently weaken security, so the boot stops here",
		strings.Join(described, ", "))

	if len(withoutFallback) > 0 {
		sort.Strings(withoutFallback)
		message += fmt.Sprintf(
			". There is no secure fallback for %s, so the variable has to be set — removing the "+
				"placeholder does not repair it, it leaves an empty signing key that verifies "+
				"tokens anyone can mint",
			strings.Join(withoutFallback, ", "))
	}

	if len(withoutFallback) < len(described) {
		message += ". For the remaining key(s) you can either set the variable or remove the " +
			"placeholder so the framework's secure default applies"
	}

	return message
}

// secretKeyFailureAdvice builds the boot error for unresolved datasource credentials.
//
// It is separate from securityKeyFailureAdvice because neither of that function's endings is
// true here. There is no secure default to fall back to, so "remove the placeholder" is no
// repair; and the no-fallback sentence it has describes a signing key, which a client secret
// is not.
func secretKeyFailureAdvice(described []string) string {
	return fmt.Sprintf(
		"datasource credential(s) reference environment variables that are not set: %s. "+
			"There is no secure fallback for a credential, so the variable has to be set — "+
			"removing the placeholder does not repair it, it leaves an empty credential that "+
			"the sign-in reports as missing or unreadable without naming the variable",
		strings.Join(described, ", "))
}

// defaultedKeyFailureAdvice builds the boot error for a security-relevant key or datasource
// credential written as `${VAR:-default}`.
//
// The default is left out of the message, which may reach a log: on these keys it can be the
// secret itself.
func defaultedKeyFailureAdvice(described []string) string {
	return fmt.Sprintf(
		"security-relevant key(s) and datasource credential(s) must not have a default: %s. "+
			"A default written in the config file is a signing key or a credential that every "+
			"deployment missing the variable shares, or a security setting that quietly weakens "+
			"there, so the boot stops here whether or not the variable is set. Write the "+
			"placeholder without the `:-` part, as ${VAR}",
		strings.Join(described, ", "))
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func parsePath(fullPath string) (string, string) {
	splitPath := strings.Split(fullPath, "/")
	return strings.Join(splitPath[:len(splitPath)-1], "/"), splitPath[len(splitPath)-1]
}
