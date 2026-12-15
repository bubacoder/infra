package labctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"

	"github.com/bubacoder/infra/tools/labctl/internal/konverter"
)

type PlanOptions struct {
	Stack, Mode string
	Convert     bool
	Kubernetes  KubernetesOptions
}

type deploymentPlan struct {
	Backend          string      `json:"backend"`
	Target           planTarget  `json:"target"`
	LiveChecks       bool        `json:"liveChecks"`
	SecretValuesRead bool        `json:"secretValuesRead"`
	Stacks           []stackPlan `json:"stacks"`
	Limitations      []string    `json:"limitations"`
}

type planTarget struct {
	Selection  string `json:"selection"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
	StateDir   string `json:"stateDir,omitempty"`
}

type stackPlan struct {
	Stack                  string              `json:"stack"`
	ConfiguredState        string              `json:"configuredState"`
	Operation              string              `json:"operation"`
	ComposeFiles           []string            `json:"composeFiles"`
	SourceServices         []string            `json:"sourceServices,omitempty"`
	ConverterConfigs       []string            `json:"converterConfigs,omitempty"`
	LoggingPolicy          string              `json:"loggingPolicy,omitempty"`
	DependencyPolicy       string              `json:"dependencyPolicy,omitempty"`
	ManagedSecretVariables []string            `json:"managedSecretVariables,omitempty"`
	RetireSecretKeys       map[string][]string `json:"retireSecretKeys,omitempty"`
	ResourcesEvaluated     bool                `json:"resourcesEvaluated"`
	Resources              []resourceRecord    `json:"resources,omitempty"`
}

// PlanConfig is offline. Conversion is explicitly opt-in and its raw output and
// diagnostics are filtered. It never opens secret references or writes receipts.
func (c *Controller) PlanConfig(ctx context.Context, filename, backend string, options PlanOptions) error {
	if filename == "" {
		return errors.New("config plan requires --config or --profile")
	}
	if options.Mode != "" && (!ValidOperation(options.Mode) || backend == "kubernetes" && options.Mode != "up" && options.Mode != "down") {
		return errors.New("unsupported plan operation override")
	}
	if options.Convert && backend != "kubernetes" {
		return errors.New("--convert is only supported for Kubernetes plans")
	}
	filename, err := filepath.Abs(filename)
	if err != nil {
		return err
	}
	entries, err := inspectionEntries(filename, backend, options.Stack, options.Kubernetes)
	if err != nil {
		return err
	}
	plan := deploymentPlan{
		Backend: backend, Stacks: []stackPlan{},
		Target: planTarget{Selection: "Docker CLI target (not resolved offline)"},
		Limitations: []string{
			"Not an executable saved plan or an authorization to deploy; apply re-reads inputs.",
			"No live ownership, drift, field-management, storage or application-readiness checks.",
		},
	}
	if backend == "kubernetes" {
		target := entries[0].kubernetes
		if target.Kubeconfig == "" || target.Context == "" || target.StateDir == "" {
			return errors.New("Kubernetes requires explicit --context, --kubeconfig and --state-dir")
		}
		plan.Target = planTarget{Selection: "explicit Kubernetes target (not verified offline)", Kubeconfig: target.Kubeconfig, Context: target.Context, StateDir: target.StateDir}
		plan.Limitations = append(plan.Limitations, "Without --convert, generated resource identities are not evaluated. Down uses existing receipts at execution, not conversion.",
			"Converted identities are generated candidates, not a receipt-reconciled mutation set; existing owned Secrets may also be retained. No credential validation or retirement-consumer checks.")
	} else {
		plan.Limitations = append(plan.Limitations, "Source service keys are not resolved container/network/volume identities; Compose interpolation, profiles and env_file behavior are not evaluated.")
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		category, name, _ := splitStack(entry.stack)
		compose := filepath.Join(c.DockerStacks, category, name, name+".yaml")
		item := stackPlan{Stack: entry.stack, ConfiguredState: entry.state, Operation: entry.state, ComposeFiles: []string{compose}}
		for key := range entry.secrets {
			item.ManagedSecretVariables = append(item.ManagedSecretVariables, key)
		}
		sort.Strings(item.ManagedSecretVariables)
		if options.Mode != "" {
			item.Operation = options.Mode
		}
		if backend == "compose" {
			if _, secret := entry.secrets["GPU_COMPOSE_SUFFIX"]; secret {
				return errors.New("GPU compose suffix must not be secret-backed")
			}
			item.ComposeFiles, err = c.composeInputs(category, name, entry.environment, nil)
			if err != nil {
				return errors.New("cannot inspect selected Compose inputs")
			}
			services := map[string]bool{}
			for _, path := range item.ComposeFiles {
				document, err := composeDocument(path)
				if err != nil {
					return errors.New("cannot inspect selected Compose inputs")
				}
				raw, _ := document["services"].(map[string]any)
				for service := range raw {
					services[service] = true
				}
			}
			for service := range services {
				item.SourceServices = append(item.SourceServices, service)
			}
			sort.Strings(item.SourceServices)
		} else {
			conversion := entry.kubernetes
			if err := expandKubernetesInputPaths(&conversion); err != nil {
				return fmt.Errorf("%s: %w", entry.stack, err)
			}
			item.ConverterConfigs = conversion.ConverterConfigs
			item.LoggingPolicy, item.DependencyPolicy = conversion.LoggingPolicy, conversion.DependencyPolicy
			item.RetireSecretKeys = conversion.RetireSecretKeys
			if item.LoggingPolicy == "" {
				item.LoggingPolicy = "converter-config/default (not evaluated)"
			}
			if item.DependencyPolicy == "" {
				item.DependencyPolicy = "converter-config/default (not evaluated)"
			}
			if options.Convert && item.Operation == "up" {
				if err := c.validateKubernetesConfigInputs(entry.stack, conversion); err != nil {
					return fmt.Errorf("%s: cannot inspect selected conversion inputs", entry.stack)
				}
				if err := resolveComposeSecrets(compose, filepath.Dir(filename), nil, entry.secrets, &conversion); err != nil {
					return fmt.Errorf("%s: %w", entry.stack, err)
				}
				resources, err := c.planConversion(ctx, compose, conversion)
				if err != nil {
					return fmt.Errorf("%s: %w", entry.stack, err)
				}
				item.Resources, item.ResourcesEvaluated = resources, true
			}
		}
		plan.Stacks = append(plan.Stacks, item)
	}
	return writeJSON(c.Out, plan)
}

func (c *Controller) planConversion(ctx context.Context, compose string, options KubernetesOptions) ([]resourceRecord, error) {
	quiet := *c
	quiet.Out, quiet.Err = io.Discard, io.Discard
	b := kubernetesBackend{controller: &quiet, options: options}
	objects, err := b.convert(ctx, compose)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, safePlanConversionError(err)
	}
	var resources []resourceRecord
	namespace := ""
	for _, object := range objects {
		r := reference(object)
		resources = append(resources, r)
		if r.Kind == "Namespace" {
			namespace = r.Name
		}
	}
	for name := range options.SecretFiles {
		resources = append(resources, resourceRecord{APIVersion: "v1", Kind: "Secret", Namespace: namespace, Name: name})
	}
	if err := validateManagedSecretConsumers(objects, options.SecretFiles); err != nil {
		return nil, err
	}
	sort.Slice(resources, func(i, j int) bool { return resources[i].key() < resources[j].key() })
	return resources, nil
}

func safePlanConversionError(cause error) error {
	if errors.Is(cause, konverter.ErrRequiredStackProfileMissing) {
		return errors.New("conversion failed: required stack profile was not found")
	}
	var validation conversionValidationError
	if errors.As(cause, &validation) {
		return fmt.Errorf("conversion validation failed: %w", validation)
	}
	return errors.New("plan conversion failed; diagnostic withheld because it may contain private values")
}

func writeJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
