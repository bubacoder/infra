package labctl

import (
	"errors"
	"fmt"
	"sort"
)

// redeployPlan is a pure identity selection. The caller must independently
// verify the live identities, bindings, consumers and target before deletion.
type redeployPlan struct {
	Delete []resourceRecord
	Retain []resourceRecord
}

// planRedeploy selects obsolete claims but retains claims present in the new
// manifest, all PVs, the namespace and owned Secrets. protectedClaims must classify every
// obsolete claim: true means its data or binding must not be deleted.
func planRedeploy(receipt stackReceipt, desired []kubeObject, protectedClaims map[string]bool) (redeployPlan, error) {
	if !validReceiptResources(receipt.Resources) {
		return redeployPlan{}, errors.New("invalid receipt; preserve recovery state")
	}
	generated := map[string]bool{}
	for _, object := range desired {
		r := reference(object)
		if !allowedResource(r) || r.Name == "" || generated[r.key()] {
			return redeployPlan{}, errors.New("invalid or duplicate desired resource")
		}
		generated[r.key()] = true
	}
	if len(generated) == 0 {
		return redeployPlan{}, errors.New("empty desired resource set")
	}
	var plan redeployPlan
	for _, r := range receipt.Resources {
		if r.UID == "" {
			return redeployPlan{}, fmt.Errorf("%s has no recorded UID; preserve receipt", r.key())
		}
		switch r.Kind {
		case "Namespace", "PersistentVolume", "Secret":
			if !generated[r.key()] {
				return redeployPlan{}, fmt.Errorf("%s retained resource absent from desired output", r.key())
			}
			plan.Retain = append(plan.Retain, r)
		case "PersistentVolumeClaim":
			if generated[r.key()] {
				plan.Retain = append(plan.Retain, r)
			} else {
				protected, classified := protectedClaims[r.key()]
				if !classified {
					return redeployPlan{}, fmt.Errorf("%s storage classification unavailable", r.key())
				}
				if protected {
					return redeployPlan{}, fmt.Errorf("%s is protected storage and cannot be removed", r.key())
				}
				plan.Delete = append(plan.Delete, r)
			}
		default:
			plan.Delete = append(plan.Delete, r)
		}
	}
	sort.Slice(plan.Delete, func(i, j int) bool { return plan.Delete[i].key() < plan.Delete[j].key() })
	sort.Slice(plan.Retain, func(i, j int) bool { return plan.Retain[i].key() < plan.Retain[j].key() })
	return plan, nil
}
