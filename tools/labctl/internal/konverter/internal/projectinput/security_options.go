package projectinput

import "fmt"

// SecurityOptions is the supported container-local security_opt subset.
type SecurityOptions struct {
	NoNewPrivileges    bool
	SeccompUnconfined  bool
	AppArmorUnconfined bool
}

// ParseSecurityOptions rejects duplicate categories before Compose normalization
// can deduplicate entries. Errors deliberately contain no option values.
func ParseSecurityOptions(options []string) (SecurityOptions, error) {
	var result SecurityOptions
	for _, option := range options {
		var target *bool
		switch option {
		case "no-new-privileges", "no-new-privileges:true", "no-new-privileges=true":
			target = &result.NoNewPrivileges
		case "seccomp:unconfined", "seccomp=unconfined":
			target = &result.SeccompUnconfined
		case "apparmor:unconfined", "apparmor=unconfined":
			target = &result.AppArmorUnconfined
		default:
			return SecurityOptions{}, fmt.Errorf("security_opt supports only enabled no-new-privileges and explicit seccomp/apparmor unconfined (: or =); custom profiles, malformed values and other options are unsupported")
		}
		if *target {
			return SecurityOptions{}, fmt.Errorf("security_opt requires at most one declaration per category; duplicates and conflicting spellings are unsupported")
		}
		*target = true
	}
	return result, nil
}
