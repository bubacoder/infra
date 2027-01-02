package labctl

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// releaseRetainedClaims removes explicitly selected PVCs from the reinstall
// ownership set while leaving their live objects and data untouched. It is for
// deliberate storage-layout changes after a completed uninstall. The archived
// receipt remains the recovery record for the released claims.
func (b *kubernetesBackend) releaseRetainedClaims(ctx context.Context, objects []kubeObject) error {
	if len(b.options.ReleaseClaims) == 0 {
		return nil
	}
	if !b.reinstall {
		return errors.New("--release-claim requires a completed uninstall/reinstall")
	}
	generated := map[string]bool{}
	for _, object := range objects {
		generated[reference(object).key()] = true
	}
	seen := map[string]bool{}
	for _, value := range b.options.ReleaseClaims {
		namespace, name, ok := strings.Cut(value, "/")
		if !ok || namespace == "" || name == "" || strings.Contains(name, "/") ||
			len(validation.IsDNS1123Label(namespace)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
			return fmt.Errorf("invalid --release-claim %q; use namespace/name", value)
		}
		claimPath := "v1/PersistentVolumeClaim/" + namespace + "/" + name
		if seen[claimPath] {
			return fmt.Errorf("duplicate --release-claim %q", value)
		}
		seen[claimPath] = true
		if generated[claimPath] {
			return fmt.Errorf("%s is still generated; remove --release-claim or retain the claim", claimPath)
		}
		retained, ok := b.retained[claimPath]
		if !ok {
			return fmt.Errorf("%s is not a retained claim in this reinstall", claimPath)
		}
		current, err := b.get(ctx, retained)
		if err != nil {
			return err
		}
		if err := b.verify(retained, current); err != nil {
			return err
		}
		delete(b.retained, claimPath)
		fmt.Fprintf(b.controller.Out, "Released %s from labctl ownership; data retained\n", claimPath)
	}
	return nil
}
