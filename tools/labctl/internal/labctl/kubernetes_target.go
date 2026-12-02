package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// Resolve credentials only inside the client boundary. Never print this output:
// flatten includes private credentials and certificate contents.
func (b *kubernetesBackend) pinTarget(ctx context.Context) (string, error) {
	var out bytes.Buffer
	if err := b.kubectl(ctx, &out, "config", "view", "--minify", "--flatten", "--raw", "-o=json"); err != nil {
		return "", err
	}
	var config struct {
		Clusters []json.RawMessage `json:"clusters"`
		Contexts []json.RawMessage `json:"contexts"`
	}
	if json.Unmarshal(out.Bytes(), &config) != nil || len(config.Clusters) != 1 || len(config.Contexts) != 1 {
		return "", errors.New("cannot pin one resolved Kubernetes target")
	}
	f, err := os.CreateTemp(b.options.StateDir, ".target-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_, writeErr := f.Write(out.Bytes())
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return "", errors.New("cannot persist private target snapshot")
	}
	b.options.Kubeconfig = path
	return path, nil
}

func (b *kubernetesBackend) kubectl(ctx context.Context, out io.Writer, args ...string) error {
	return b.kubectlWithDiagnostics(ctx, out, b.controller.Err, args...)
}

func (b *kubernetesBackend) kubectlWithDiagnostics(ctx context.Context, out, diagnostics io.Writer, args ...string) error {
	return b.kubectlWithInput(ctx, nil, out, diagnostics, args...)
}

func (b *kubernetesBackend) kubectlWithInput(ctx context.Context, in io.Reader, out, diagnostics io.Writer, args ...string) error {
	base := []string{"--kubeconfig", b.options.Kubeconfig, "--context", b.options.Context, "--request-timeout=30s"}
	return b.commands.Run(ctx, "kubectl", Invocation{
		Args: append(base, args...), Stdin: in, Stdout: out, Stderr: diagnostics,
	})
}

func (b *kubernetesBackend) get(ctx context.Context, r resourceRecord) (kubeObject, error) {
	// kubectl hides managedFields by default, including in JSON output.
	// Ownership migration must see the server's actual field managers.
	args := []string{"get", r.resource(), r.Name, "--ignore-not-found", "--show-managed-fields", "-o", "json"}
	if r.Namespace != "" {
		args = append(args, "--namespace", r.Namespace)
	}
	var out bytes.Buffer
	var err error
	if r.Kind == "Secret" {
		err = b.kubectlWithDiagnostics(ctx, &out, io.Discard, args...)
	} else {
		err = b.kubectl(ctx, &out, args...)
	}
	if err != nil {
		if r.Kind == "Secret" {
			return nil, errors.New("could not inspect owned Secret")
		}
		return nil, err
	}
	if len(bytes.TrimSpace(out.Bytes())) == 0 {
		return nil, nil
	}
	var object kubeObject
	if json.Unmarshal(out.Bytes(), &object) != nil || text(object.metadata(), "uid") == "" ||
		reference(object).key() != r.key() {
		return nil, errors.New("invalid resource identity returned by kubectl")
	}
	return object, nil
}
