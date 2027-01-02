package labctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RedeployConfig resolves the same explicit inputs used by a configured up.
func (c *Controller) RedeployConfig(ctx context.Context, commands Commands, filename, stack string, target KubernetesOptions, confirm bool) error {
	entries, err := c.loadKubernetesConfigSelection(filename, "up", target, stack)
	if err != nil {
		return err
	}
	return c.KubernetesRedeploy(ctx, commands, stack, entries[0].options, confirm)
}

// KubernetesRedeploy previews or executes one receipt-owned replacement.
// The stack lock and pinned target remain held through uninstall and reinstall.
func (c *Controller) KubernetesRedeploy(ctx context.Context, commands Commands, stack string, options KubernetesOptions, confirm bool) error {
	category, service, err := splitStack(stack)
	if err != nil {
		return err
	}
	stack = filepath.ToSlash(filepath.Join(category, service))
	if options.Context == "" || options.Kubeconfig == "" || options.StateDir == "" {
		return errors.New("Kubernetes requires explicit --context, --kubeconfig and --state-dir")
	}
	if err := validateSecretOptions(options.SecretFiles); err != nil {
		return err
	}
	if len(options.RetireSecretKeys) != 0 {
		return errors.New("redeploy does not combine with Secret key retirement; complete retirement separately")
	}
	b := &kubernetesBackend{controller: c, commands: commands, options: options}
	lock, err := b.lockStack(stack)
	if err != nil {
		return err
	}
	defer os.Remove(lock)
	snapshot, err := b.pinTarget(ctx)
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)
	var cluster bytes.Buffer
	if err := b.kubectl(ctx, &cluster, "get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}"); err != nil {
		return err
	}
	if strings.TrimSpace(cluster.String()) == "" {
		return errors.New("cluster identity is empty")
	}
	if err := b.loadReceipt("redeploy", stack, cluster.String()); err != nil {
		return err
	}
	compose := filepath.Join(c.DockerStacks, category, service, service+".yaml")
	objects, err := b.convert(ctx, compose)
	if err != nil {
		return err
	}
	objects, err = b.addManagedSecrets(objects)
	if err != nil {
		return err
	}
	digest, err := redeployDesiredDigest(objects)
	if err != nil {
		return err
	}
	selection, err := b.redeploySelection(ctx, objects, digest)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.Out, "Redeploy preview: selected claims may lose all data; retained PVs and claims are not deleted.")
	existing := map[string]bool{}
	for _, r := range b.receipt.Resources {
		existing[r.key()] = true
	}
	for _, object := range objects {
		r := reference(object)
		if !existing[r.key()] {
			fmt.Fprintf(c.Out, "Create %s\n", r.key())
		}
	}
	if err := b.uninstallSelection(ctx, confirm, true, selection, digest); err != nil {
		return err
	}
	if !confirm {
		fmt.Fprintln(c.Out, "Preview only; repeat with --confirm-data-loss to execute.")
		return nil
	}
	if err := b.prepareReinstall(ctx); err != nil {
		return err
	}
	return b.startPrepared(ctx, objects)
}

// Digest generated inputs and Secret key names, but never Secret values.
func redeployDesiredDigest(objects []kubeObject) (string, error) {
	copyObjects := make([]kubeObject, 0, len(objects))
	for _, object := range objects {
		copy := make(kubeObject, len(object))
		for key, value := range object {
			if text(object, "kind") == "Secret" && (key == "data" || key == "stringData") {
				fields, ok := value.(map[string]any)
				if !ok {
					return "", errors.New("invalid Secret data in redeploy inputs")
				}
				names := make([]string, 0, len(fields))
				for name := range fields {
					names = append(names, name)
				}
				sort.Strings(names)
				copy[key] = names
				continue
			}
			copy[key] = value
		}
		copyObjects = append(copyObjects, copy)
	}
	sort.Slice(copyObjects, func(i, j int) bool {
		return reference(copyObjects[i]).key() < reference(copyObjects[j]).key()
	})
	data, err := json.Marshal(copyObjects)
	if err != nil {
		return "", errors.New("cannot fingerprint redeploy inputs")
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func (b *kubernetesBackend) redeploySelection(ctx context.Context, desired []kubeObject, digest string) (map[string]bool, error) {
	desiredKeys := map[string]bool{}
	for _, object := range desired {
		desiredKeys[reference(object).key()] = true
	}
	obsoleteClaims := map[string]bool{}
	for _, r := range b.receipt.Resources {
		if r.Kind == "PersistentVolumeClaim" && !desiredKeys[r.key()] {
			obsoleteClaims[r.Name] = true
		}
	}
	for _, object := range desired {
		if !reference(object).workload() || len(obsoleteClaims) == 0 {
			continue
		}
		uses, err := pvcReferences(object, obsoleteClaims)
		if err != nil {
			return nil, err
		}
		if uses {
			return nil, errors.New("desired workload references an obsolete claim; refusing data deletion")
		}
	}
	protected := map[string]bool{}
	if journal := b.receipt.Uninstall; journal != nil {
		if !journal.Redeploy || journal.DesiredDigest != digest {
			return nil, errors.New("different or non-redeploy uninstall in progress; preserve receipt")
		}
		for _, r := range b.receipt.Resources {
			if r.Kind == "PersistentVolumeClaim" && !desiredKeys[r.key()] {
				_, selected := journal.Selected[r.key()]
				if !selected {
					return nil, errors.New("retained claim absent from desired output; preserve receipt")
				}
				protected[r.key()] = false
				current, err := b.get(ctx, r)
				if err != nil {
					return nil, err
				}
				if current != nil {
					if err := b.validateRedeployClaim(ctx, r, current); err != nil {
						return nil, err
					}
				} else if !journal.Selected[r.key()] {
					return nil, errors.New("claim missing without durable delete intent")
				}
			}
		}
		plan, err := planRedeploy(b.receipt, desired, protected)
		if err != nil {
			return nil, err
		}
		selection := redeploySelectionMap(plan)
		if !sameSelection(selection, journal.Selected) {
			return nil, errors.New("redeploy selection changed; preserve receipt")
		}
		if err := b.checkRedeployNewObjects(ctx, desired); err != nil {
			return nil, err
		}
		return selection, nil
	}
	for _, r := range b.receipt.Resources {
		if r.Kind != "PersistentVolumeClaim" || desiredKeys[r.key()] {
			continue
		}
		current, err := b.get(ctx, r)
		if err != nil {
			return nil, err
		}
		if current == nil {
			return nil, errors.New("claim missing before redeploy; preserve receipt")
		}
		if err := b.validateRedeployClaim(ctx, r, current); err != nil {
			return nil, err
		}
		protected[r.key()] = false
	}
	plan, err := planRedeploy(b.receipt, desired, protected)
	if err != nil {
		return nil, err
	}
	selection := redeploySelectionMap(plan)
	if err := b.checkRedeployNewObjects(ctx, desired); err != nil {
		return nil, err
	}
	return selection, nil
}

// No newly desired identity may already exist; do not adopt foreign resources.
func (b *kubernetesBackend) checkRedeployNewObjects(ctx context.Context, desired []kubeObject) error {
	known := map[string]bool{}
	for _, r := range b.receipt.Resources {
		known[r.key()] = true
	}
	for _, object := range desired {
		r := reference(object)
		if known[r.key()] {
			continue
		}
		current, err := b.get(ctx, r)
		if err != nil {
			return err
		}
		if current != nil {
			return fmt.Errorf("%s newly desired resource exists; refusing adoption", r.key())
		}
	}
	return nil
}

func redeploySelectionMap(plan redeployPlan) map[string]bool {
	selection := make(map[string]bool, len(plan.Delete))
	for _, r := range plan.Delete {
		selection[r.key()] = false
	}
	return selection
}

// Only the explicitly identified local-path provisioner is eligible for
// automatic retirement; NFS and all unknown or ambiguous backends fail closed.
func (b *kubernetesBackend) validateRedeployClaim(ctx context.Context, r resourceRecord, claim kubeObject) error {
	if err := b.verify(r, claim); err != nil {
		return err
	}
	spec, ok := claim["spec"].(map[string]any)
	if !ok || text(spec, "volumeName") == "" {
		return errors.New("claim binding unavailable; preserve receipt")
	}
	name := text(spec, "volumeName")
	for _, owned := range b.receipt.Resources {
		if owned.Kind == "PersistentVolume" && owned.Name == name {
			return errors.New("claim uses a retained PV; refusing data deletion")
		}
	}
	pv, err := b.get(ctx, resourceRecord{APIVersion: "v1", Kind: "PersistentVolume", Name: name})
	if err != nil || pv == nil {
		return errors.New("bound PV unavailable; preserve receipt")
	}
	pvSpec, ok := pv["spec"].(map[string]any)
	if !ok {
		return errors.New("bound PV specification unavailable")
	}
	ref, _ := pvSpec["claimRef"].(map[string]any)
	annotations, _ := pv.metadata()["annotations"].(map[string]any)
	if text(ref, "name") != r.Name || text(ref, "namespace") != r.Namespace || text(ref, "uid") != r.UID ||
		text(spec, "storageClassName") != "local-path" || text(pvSpec, "storageClassName") != "local-path" ||
		text(annotations, "pv.kubernetes.io/provisioned-by") != "rancher.io/local-path" ||
		text(pvSpec, "persistentVolumeReclaimPolicy") != "Delete" ||
		pvSpec["nfs"] != nil || pvSpec["csi"] != nil || (pvSpec["hostPath"] == nil && pvSpec["local"] == nil) {
		return errors.New("claim is not a verified disposable local-path volume; preserve data")
	}
	return nil
}
