package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
)

type stackStatus struct {
	Backend           string            `json:"backend"`
	Target            planTarget        `json:"target"`
	ClusterUID        string            `json:"clusterUID,omitempty"`
	Stack             string            `json:"stack"`
	ConfiguredState   string            `json:"configuredState"`
	SubmittedIntent   string            `json:"submittedIntent"`
	Ownership         string            `json:"ownership"`
	ApplicationHealth string            `json:"applicationHealth"`
	Resources         []resourceStatus  `json:"resources,omitempty"`
	Containers        []containerStatus `json:"containers,omitempty"`
	ContainerCount    *int              `json:"containerCount,omitempty"`
}

type resourceStatus struct {
	Resource    resourceRecord         `json:"resource"`
	Ownership   string                 `json:"ownership"`
	Observation *deploymentObservation `json:"observation,omitempty"`
}

type deploymentObservation struct {
	State              string `json:"state"`
	SpecReplicas       int64  `json:"specReplicas"`
	Replicas           int64  `json:"replicas"`
	UpdatedReplicas    int64  `json:"updatedReplicas"`
	ReadyReplicas      int64  `json:"readyReplicas"`
	AvailableReplicas  int64  `json:"availableReplicas"`
	Generation         int64  `json:"generation"`
	ObservedGeneration int64  `json:"observedGeneration"`
}

// Only these ps fields may be serialized; Command, labels, mounts and other
// potentially sensitive fields from Docker are intentionally discarded.
type containerStatus struct {
	Name     string `json:"name"`
	Service  string `json:"service"`
	State    string `json:"state"`
	Health   string `json:"health"`
	ExitCode int    `json:"exitCode"`
}

func (c *Controller) StatusConfig(ctx context.Context, commands Commands, filename, backend, stack string, target KubernetesOptions) error {
	if _, _, err := splitStack(stack); err != nil {
		return err
	}
	entries, err := inspectionEntries(filename, backend, stack, target)
	if err != nil {
		return err
	}
	if len(entries) != 1 {
		return errors.New("status requires one registered stack")
	}
	entry := entries[0]
	if backend == "kubernetes" {
		target.Kubeconfig, target.Context, target.StateDir = entry.kubernetes.Kubeconfig, entry.kubernetes.Context, entry.kubernetes.StateDir
		status, err := c.kubernetesStatus(ctx, commands, stack, entry.state, target)
		if outputErr := writeJSON(c.Out, status); outputErr != nil {
			return outputErr
		}
		return err
	}
	return c.composeStatus(ctx, entry)
}

// KubernetesStatus can inspect a receipt without a services manifest; configured
// intent is then unknown. No Konverter or secret file reference is needed.
func (c *Controller) KubernetesStatus(ctx context.Context, commands Commands, stack string, target KubernetesOptions) error {
	status, err := c.kubernetesStatus(ctx, commands, stack, "unknown", target)
	if outputErr := writeJSON(c.Out, status); outputErr != nil {
		return outputErr
	}
	return err
}

func (c *Controller) kubernetesStatus(ctx context.Context, commands Commands, stack, configured string, target KubernetesOptions) (stackStatus, error) {
	status := stackStatus{Backend: "kubernetes", Stack: stack, ConfiguredState: configured, SubmittedIntent: "not-recorded", Ownership: "unverified", ApplicationHealth: "not-verified"}
	status.Target = planTarget{Selection: "explicit Kubernetes target", Kubeconfig: target.Kubeconfig, Context: target.Context, StateDir: target.StateDir}
	if _, _, err := splitStack(stack); err != nil {
		return status, err
	}
	if target.Kubeconfig == "" || target.Context == "" || target.StateDir == "" {
		return status, errors.New("Kubernetes requires explicit --context, --kubeconfig and --state-dir")
	}
	if target.Konverter != "" || conversionInputsSpecified(target) {
		return status, errors.New("status does not accept conversion inputs")
	}
	// Unlike deployment, inspection must not initialize a new state directory.
	info, err := os.Lstat(target.StateDir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return status, errors.New("status requires an existing real private state directory")
	}
	quiet := *c
	quiet.Out, quiet.Err = io.Discard, io.Discard
	b := kubernetesBackend{controller: &quiet, commands: commands, options: target}
	lock, err := b.lockStack(stack)
	if err != nil {
		return status, errors.New("cannot lock stack for inspection; preserve existing state and locks")
	}
	defer os.Remove(lock)
	info, err = os.Lstat(b.stateFile)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return status, errors.New("status requires an existing private regular receipt; no adoption")
	}
	snapshot, err := b.pinTarget(ctx)
	if err != nil {
		return status, errors.New("cannot pin explicit status target")
	}
	defer os.Remove(snapshot)
	var cluster bytes.Buffer
	if err := b.kubectl(ctx, &cluster, "get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}"); err != nil {
		return status, errors.New("cannot read status cluster identity")
	}
	if strings.TrimSpace(cluster.String()) == "" {
		return status, errors.New("cluster identity is empty")
	}
	if err := b.loadReceipt("down", stack, cluster.String()); err != nil {
		return status, errors.New("invalid or wrong-cluster receipt; preserve recovery state")
	}
	status.ClusterUID = b.receipt.Cluster
	verified := true
	for _, resource := range b.receipt.Resources {
		row := resourceStatus{Resource: resource, Ownership: "verified"}
		if resource.UID == "" {
			row.Ownership = "uid-not-recorded"
			verified = false
			status.Resources = append(status.Resources, row)
			continue
		}
		live, err := b.get(ctx, resource)
		switch {
		case err != nil:
			row.Ownership = "read-error"
		case live == nil:
			row.Ownership = "missing"
		case b.verify(resource, live) != nil:
			row.Ownership = "mismatch"
		default:
			if resource.workload() {
				row.Observation = observeDeployment(live)
			}
		}
		if row.Ownership != "verified" {
			verified = false
		}
		status.Resources = append(status.Resources, row)
	}
	if !verified {
		status.Ownership = "failed"
		return status, errors.New("receipt verification failed; no resources changed")
	}
	status.Ownership = "verified"
	return status, nil
}

func observeDeployment(object kubeObject) *deploymentObservation {
	var raw struct {
		Metadata struct {
			Generation int64 `json:"generation"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int64 `json:"replicas"`
			Paused   bool   `json:"paused"`
		} `json:"spec"`
		Status struct {
			ObservedGeneration *int64 `json:"observedGeneration"`
			Replicas           int64  `json:"replicas"`
			Updated            int64  `json:"updatedReplicas"`
			Ready              int64  `json:"readyReplicas"`
			Available          int64  `json:"availableReplicas"`
			Terminating        *int64 `json:"terminatingReplicas"`
		} `json:"status"`
	}
	observation := &deploymentObservation{State: "unknown"}
	data, err := json.Marshal(object)
	if err != nil || json.Unmarshal(data, &raw) != nil || raw.Spec.Replicas == nil || *raw.Spec.Replicas < 0 {
		return observation
	}
	observation.SpecReplicas, observation.Generation = *raw.Spec.Replicas, raw.Metadata.Generation
	observation.Replicas, observation.UpdatedReplicas = raw.Status.Replicas, raw.Status.Updated
	observation.ReadyReplicas, observation.AvailableReplicas = raw.Status.Ready, raw.Status.Available
	if raw.Status.ObservedGeneration == nil || raw.Metadata.Generation < 1 {
		return observation
	}
	observation.ObservedGeneration = *raw.Status.ObservedGeneration
	observation.State = "progressing"
	if raw.Spec.Paused {
		observation.State = "paused"
	} else if *raw.Status.ObservedGeneration >= raw.Metadata.Generation {
		if raw.Status.Terminating == nil {
			observation.State = "unknown"
		} else if *raw.Spec.Replicas == 0 && raw.Status.Replicas == 0 && *raw.Status.Terminating == 0 {
			observation.State = "scaled-to-zero"
		} else if *raw.Spec.Replicas > 0 && raw.Status.Replicas == *raw.Spec.Replicas &&
			raw.Status.Updated == *raw.Spec.Replicas && raw.Status.Ready == *raw.Spec.Replicas &&
			raw.Status.Available == *raw.Spec.Replicas && *raw.Status.Terminating == 0 {
			observation.State = "rollout-ready"
		}
	}
	return observation
}

func (c *Controller) composeStatus(ctx context.Context, entry inspectionEntry) error {
	if _, secret := entry.secrets["GPU_COMPOSE_SUFFIX"]; secret {
		return errors.New("GPU compose suffix must not be secret-backed")
	}
	if _, secret := entry.secrets["COMPOSE_PROJECT_NAME"]; secret {
		return errors.New("Compose project name must not be secret-backed")
	}
	category, name, _ := splitStack(entry.stack)
	files, err := c.composeInputs(category, name, entry.environment, nil)
	if err != nil {
		return errors.New("cannot inspect selected Compose inputs")
	}
	// ps may interpolate the model, but must never need actual credential values.
	// Reject secret-dependent project identity instead of querying another project.
	for _, file := range files {
		document, err := composeDocument(file)
		if err != nil {
			return errors.New("cannot inspect selected Compose inputs")
		}
		project, _ := document["name"].(string)
		if projectUsesSecret(project, entry.secrets) {
			return errors.New("Compose project name must not depend on a secret")
		}
	}
	env := entry.environment
	for key := range entry.secrets {
		env[key] = "labctl-status-placeholder"
	}
	var output bytes.Buffer
	args := append([]string{"compose"}, composeFileArgs(files)...)
	args = append(args, "--env-file", os.DevNull, "ps", "--all", "--format", "json")
	if err := c.Docker.Run(ctx, Invocation{Args: args, Env: env, Stdout: &output, Stderr: io.Discard}); err != nil {
		return errors.New("cannot read Compose status; raw diagnostics withheld")
	}
	containers, err := parseContainerStatus(output.Bytes())
	if err != nil {
		return err
	}
	status := stackStatus{Backend: "compose", Stack: entry.stack, ConfiguredState: entry.state, SubmittedIntent: "not-recorded", Ownership: "not-tracked", ApplicationHealth: "not-verified", Containers: containers}
	status.Target = planTarget{Selection: "invoking Docker CLI target (not independently verified)"}
	count := len(containers)
	status.ContainerCount = &count
	return writeJSON(c.Out, status)
}

// Scan variable names, including nested operator expressions, without confusing
// prefixes or escaped $$ with actual interpolation.
func projectUsesSecret(project string, secrets map[string]secretFileReference) bool {
	isFirst := func(b byte) bool { return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
	isRest := func(b byte) bool { return isFirst(b) || b >= '0' && b <= '9' }
	for i := 0; i < len(project); i++ {
		if project[i] != '$' || i+1 == len(project) {
			continue
		}
		if project[i+1] == '$' {
			i++
			continue
		}
		start := i + 1
		if project[start] == '{' {
			start++
		}
		if start >= len(project) || !isFirst(project[start]) {
			continue
		}
		end := start + 1
		for end < len(project) && isRest(project[end]) {
			end++
		}
		if _, secret := secrets[project[start:end]]; secret {
			return true
		}
		i = end - 1
	}
	return false
}

func parseContainerStatus(data []byte) ([]containerStatus, error) {
	type dockerRow struct {
		Name, Service, State, Health string
		ExitCode                     int
	}
	var raw []dockerRow
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '[' {
		if json.Unmarshal(data, &raw) != nil {
			return nil, errors.New("invalid Compose status response")
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var row dockerRow
			err := decoder.Decode(&row)
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, errors.New("invalid Compose status response")
			}
			raw = append(raw, row)
		}
	}
	result := []containerStatus{}
	for _, row := range raw {
		if row.Name == "" || row.Service == "" || row.State == "" {
			return nil, errors.New("incomplete Compose status response")
		}
		health := row.Health
		if health == "" {
			health = "not-reported"
		}
		result = append(result, containerStatus{Name: row.Name, Service: row.Service, State: row.State, Health: health, ExitCode: row.ExitCode})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Service+"/"+result[i].Name < result[j].Service+"/"+result[j].Name
	})
	return result, nil
}
