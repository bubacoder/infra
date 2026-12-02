package labctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

const catalogSourceAnnotation = "konverter.homepage/catalog-source"
const catalogClusterAnnotation = "konverter.homepage/catalog-cluster"

var catalogRecordName = regexp.MustCompile(`^[0-9a-f]+\.json$`)
var catalogDigestValue = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Bound directory scanning independently of the number of published records:
// temporary files do not count as records, but cannot make the scan unbounded.
func catalogSourceNames(root *os.Root) ([]string, error) {
	handle, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	names, err := handle.Readdirnames(513)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(names) > 512 {
		return nil, errors.New("catalog directory exceeds 512 entries")
	}
	records := make([]string, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !catalogRecordName.MatchString(name) {
			return nil, errors.New("unknown catalog source filename")
		}
		records = append(records, name)
		if len(records) > 256 {
			return nil, errors.New("catalog exceeds 256 records")
		}
	}
	sort.Strings(records)
	return records, nil
}

func readPublishedCatalogFile(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > catalogRecordLimit {
		return nil, errors.New("catalog sources must be private bounded regular files")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, catalogRecordLimit+1))
	if err == nil && len(data) > catalogRecordLimit {
		return nil, errors.New("catalog source exceeds 1 MiB")
	}
	return data, err
}

func publishedCatalogDigest(records map[string]catalogRecord) string {
	names := []string{}
	for name, r := range records {
		if len(r.Entries) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		record := records[name]
		record.Entries = append([]catalogEntry{}, record.Entries...)
		sort.Slice(record.Entries, func(i, j int) bool { return record.Entries[i].Workload.key() < record.Entries[j].Workload.key() })
		data, _ := json.Marshal(record)
		h.Write([]byte(name + "\x00"))
		h.Write(data)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (b *kubernetesBackend) verifyCatalogSources(ctx context.Context, objects []kubeObject) error {
	wants := map[string]bool{}
	for _, object := range objects {
		annotations, _ := object.metadata()["annotations"].(map[string]any)
		digest, exists := annotations[catalogSourceAnnotation]
		_, clusterExists := annotations[catalogClusterAnnotation]
		if !exists && !clusterExists {
			continue
		}
		value, ok := digest.(string)
		if !objectIsCatalogConsumer(object) || !ok || !catalogDigestValue.MatchString(value) || text(annotations, catalogClusterAnnotation) != b.receipt.Cluster {
			return errors.New("invalid catalog consumer source/cluster marker")
		}
		wants[value] = true
	}
	if len(wants) == 0 {
		return nil
	}
	directory := filepath.Join(b.options.StateDir, "catalog")
	info, err := os.Lstat(directory)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("catalog source directory must be real and private")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	receipts, err := os.OpenRoot(b.options.StateDir)
	if err != nil {
		return err
	}
	defer receipts.Close()
	names, err := catalogSourceNames(root)
	if err != nil {
		return err
	}
	records := map[string]catalogRecord{}
	total, cards := 0, 0
	for _, name := range names {
		data, err := readPublishedCatalogFile(root, name)
		if err != nil {
			return err
		}
		receiptData, err := readPublishedCatalogFile(receipts, name)
		if err != nil {
			return err
		}
		total += len(data) + len(receiptData)
		if total > 4*catalogRecordLimit {
			return errors.New("catalog snapshot exceeds 4 MiB")
		}
		var record catalogRecord
		var receipt stackReceipt
		if err := strictCatalogJSON(data, &record); err != nil {
			return err
		}
		if err := strictCatalogJSON(receiptData, &receipt); err != nil {
			return err
		}
		if record.Version != 1 || record.Cluster != b.receipt.Cluster || record.Stack == "" || record.Owner == "" || record.Entries == nil ||
			len(record.Entries) > 128 || name != hex.EncodeToString([]byte(record.Stack))+".json" ||
			receipt.Version != 1 || !validReceiptResources(receipt.Resources) || receipt.Stack != record.Stack ||
			receipt.Owner != record.Owner || receipt.Cluster != record.Cluster {
			return errors.New("catalog source is not bound to this cluster's receipt")
		}
		cards += len(record.Entries)
		if cards > 1024 {
			return errors.New("catalog exceeds 1024 cards")
		}
		sourceBackend := *b
		sourceBackend.receipt = receipt
		for _, entry := range record.Entries {
			if err := entry.Card.validateIdentity(entry.Workload); err != nil {
				return err
			}
			found := false
			for _, ref := range receipt.Resources {
				if ref == entry.Workload && ref.UID != "" {
					found = true
				}
			}
			if !found {
				return errors.New("catalog workload UID absent from source receipt")
			}
			live, err := sourceBackend.get(ctx, entry.Workload)
			if err != nil {
				return err
			}
			if err := sourceBackend.verify(entry.Workload, live); err != nil {
				return err
			}
			if live == nil {
				return errors.New("catalog source workload missing")
			}
			if err := entry.Card.validate(entry.Workload, live); err != nil {
				return err
			}
			annotations, _ := live.metadata()["annotations"].(map[string]any)
			var card catalogCard
			if err := strictCatalogJSON([]byte(text(annotations, catalogAnnotation)), &card); err != nil {
				return err
			}
			actual, _ := json.Marshal(card)
			wanted, _ := json.Marshal(entry.Card)
			if !bytes.Equal(actual, wanted) {
				return errors.New("catalog source descriptor changed since publication")
			}
		}
		records[name] = record
	}
	digest := publishedCatalogDigest(records)
	for want := range wants {
		if want != digest {
			return errors.New("catalog changed during conversion or configured source differs from target state")
		}
	}
	return nil
}

func objectIsCatalogConsumer(object kubeObject) bool {
	return reference(object).workload()
}
