package labctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"unicode"
)

const catalogAnnotation = "konverter.homepage/catalog-entry"
const catalogRecordLimit = 1024 * 1024

// This is a bounded public wire format, not arbitrary Homepage configuration.
type catalogCard struct {
	Version     int    `json:"version"`
	Group       string `json:"group"`
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	PodSelector string `json:"podSelector"`
	Icon        string `json:"icon,omitempty"`
	Description string `json:"description,omitempty"`
	Weight      *int32 `json:"weight,omitempty"`
	Instance    string `json:"instance,omitempty"`
}

type catalogEntry struct {
	Workload resourceRecord `json:"workload"`
	Card     catalogCard    `json:"card"`
}

type catalogRecord struct {
	Version int            `json:"version"`
	Stack   string         `json:"stack"`
	Cluster string         `json:"clusterUID"`
	Owner   string         `json:"owner"`
	Entries []catalogEntry `json:"entries"`
}

func strictCatalogJSON(data []byte, output any) error {
	// encoding/json otherwise accepts duplicate keys, including nested keys.
	scan := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueCatalogJSON(scan, reflect.TypeOf(output)); err != nil {
		return errors.New("invalid, duplicate, or incorrectly cased catalog JSON fields")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil {
		return errors.New("invalid catalog JSON schema")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("catalog requires one JSON value")
	}
	return nil
}

func uniqueCatalogJSON(decoder *json.Decoder, typ reflect.Type) error {
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	if delim != '{' && delim != '[' {
		return errors.New("invalid JSON delimiter")
	}
	keys := map[string]bool{}
	for decoder.More() {
		var child reflect.Type
		if delim == '{' {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || keys[name] {
				return errors.New("duplicate catalog field")
			}
			keys[name] = true
			if typ != nil && typ.Kind() == reflect.Struct {
				for i := 0; i < typ.NumField(); i++ {
					field := typ.Field(i)
					if !field.IsExported() {
						continue
					}
					fieldName := strings.Split(field.Tag.Get("json"), ",")[0]
					if fieldName == "" {
						fieldName = field.Name
					}
					if fieldName != "-" && fieldName == name {
						child = field.Type
						break
					}
				}
				if child == nil {
					return errors.New("unknown catalog field")
				}
			} else if typ != nil && typ.Kind() == reflect.Map {
				child = typ.Elem()
			}
		} else if typ != nil && (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array) {
			child = typ.Elem()
		}
		if err := uniqueCatalogJSON(decoder, child); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}
func (card catalogCard) validateIdentity(workload resourceRecord) error {
	if card.Version != 1 || strings.TrimSpace(card.Group) == "" || strings.TrimSpace(card.Name) == "" ||
		card.Namespace != workload.Namespace || !workload.workload() {
		return errors.New("invalid catalog card identity")
	}
	for _, value := range []string{card.Group, card.Name, card.Namespace, card.PodSelector, card.Icon, card.Description, card.Instance} {
		if strings.Contains(value, "{{") || strings.Contains(value, "}}") || strings.ContainsFunc(value, unicode.IsControl) {
			return errors.New("catalog metadata cannot contain templates or control characters")
		}
	}
	if strings.HasPrefix(card.Icon, "//") {
		return errors.New("unsupported catalog icon URL")
	}
	if strings.Contains(card.Icon, ":") {
		u, err := url.Parse(card.Icon)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.ForceQuery {
			return errors.New("unsafe catalog icon URL")
		}
	}
	want := "app.kubernetes.io/instance=" + workload.Name + ",app.kubernetes.io/name=" + workload.Namespace
	if card.PodSelector != want {
		return errors.New("catalog selector must exactly identify its workload")
	}
	return nil
}

func (card catalogCard) validate(workload resourceRecord, object kubeObject) error {
	if err := card.validateIdentity(workload); err != nil {
		return err
	}
	spec, _ := object["spec"].(map[string]any)
	selector, _ := spec["selector"].(map[string]any)
	match, _ := selector["matchLabels"].(map[string]any)
	if expressions, exists := selector["matchExpressions"]; exists {
		list, ok := expressions.([]any)
		if !ok || len(list) != 0 {
			return errors.New("catalog Deployment selector cannot contain matchExpressions")
		}
	}
	if len(match) != 2 || text(match, "app.kubernetes.io/instance") != workload.Name ||
		text(match, "app.kubernetes.io/name") != workload.Namespace {
		return errors.New("catalog descriptor does not match the Deployment selector")
	}
	return nil
}

func catalogDescriptors(objects []kubeObject) ([]catalogEntry, error) {
	entries := []catalogEntry{}
	names := map[string]bool{}
	for _, object := range objects {
		annotations, _ := object.metadata()["annotations"].(map[string]any)
		raw, exists := annotations[catalogAnnotation]
		if !exists {
			continue
		}
		value, ok := raw.(string)
		if !ok || len(value) > 64*1024 {
			return nil, errors.New("catalog descriptor must be a JSON string of at most 64 KiB")
		}
		var card catalogCard
		if err := strictCatalogJSON([]byte(value), &card); err != nil {
			return nil, err
		}
		r := reference(object)
		if err := card.validate(r, object); err != nil {
			return nil, err
		}
		key := card.Group + "\x00" + card.Name
		if names[key] {
			return nil, errors.New("duplicate catalog group/name within stack")
		}
		names[key] = true
		entries = append(entries, catalogEntry{Workload: r, Card: card})
	}
	if len(entries) > 128 {
		return nil, errors.New("catalog supports at most 128 cards per stack")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Workload.key() < entries[j].Workload.key() })
	return entries, nil
}

func (b *kubernetesBackend) catalogPath() string {
	return filepath.Join(b.options.StateDir, "catalog", filepath.FromSlash(b.receipt.Stack)+".json")
}

// Refuse foreign or unsafe publication state before cluster writes, and recheck
// it immediately before publication. A failed operation never clears old cards.
func (b *kubernetesBackend) checkCatalogDestination() (os.FileInfo, error) {
	path := b.catalogPath()
	directory := filepath.Dir(path)
	if _, err := privateStatePath(b.options.StateDir, path, true); err != nil {
		return nil, err
	}
	if err := os.Mkdir(directory, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("catalog directory must be real and private")
	}
	info, err = os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > catalogRecordLimit {
		return nil, errors.New("catalog record must be a private bounded regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	content, err := io.ReadAll(io.LimitReader(f, catalogRecordLimit+1))
	if err != nil {
		return nil, err
	}
	if len(content) > catalogRecordLimit {
		return nil, errors.New("catalog record exceeds 1 MiB")
	}
	var record catalogRecord
	if err := strictCatalogJSON(content, &record); err != nil {
		return nil, err
	}
	if record.Version != 1 || record.Stack != b.receipt.Stack || record.Cluster != b.receipt.Cluster || record.Owner != b.receipt.Owner {
		return nil, errors.New("catalog ownership/cluster mismatch; adoption is unsupported")
	}
	return info, nil
}

func (b *kubernetesBackend) catalogRecord(entries []catalogEntry) catalogRecord {
	return catalogRecord{Version: 1, Stack: b.receipt.Stack, Cluster: b.receipt.Cluster, Owner: b.receipt.Owner, Entries: entries}
}

func (b *kubernetesBackend) publishCatalog(ctx context.Context, objects []kubeObject) error {
	entries, err := catalogDescriptors(objects)
	if err != nil {
		return err
	}
	for i := range entries {
		entry := &entries[i]
		var expected resourceRecord
		for _, r := range b.receipt.Resources {
			if r.key() == entry.Workload.key() {
				expected = r
			}
		}
		if expected.UID == "" {
			return errors.New("catalog workload has no verified receipt UID")
		}
		live, err := b.get(ctx, expected)
		if err != nil {
			return err
		}
		if err := b.verify(expected, live); err != nil {
			return err
		}
		if live == nil {
			return errors.New("catalog workload missing after apply")
		}
		annotations, _ := live.metadata()["annotations"].(map[string]any)
		var actual catalogCard
		if err := strictCatalogJSON([]byte(text(annotations, catalogAnnotation)), &actual); err != nil {
			return err
		}
		actualJSON, _ := json.Marshal(actual)
		wantedJSON, _ := json.Marshal(entry.Card)
		if !bytes.Equal(actualJSON, wantedJSON) {
			return errors.New("live catalog descriptor differs from desired state")
		}
		if err := actual.validate(expected, live); err != nil {
			return err
		}
		entry.Workload = expected
	}
	content, err := json.MarshalIndent(b.catalogRecord(entries), "", "  ")
	if err != nil {
		return err
	}
	if len(content) > catalogRecordLimit {
		return errors.New("catalog record exceeds 1 MiB")
	}
	previous, err := b.checkCatalogDestination()
	if err != nil {
		return err
	}
	path := b.catalogPath()
	f, err := os.CreateTemp(filepath.Dir(path), ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(content, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if previous == nil {
		// Conditional creation cannot clobber a competing file.
		return os.Link(f.Name(), path)
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(previous, current) {
		return errors.New("catalog publication target changed; preserve state")
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("cannot publish catalog: %w", err)
	}
	return nil
}
