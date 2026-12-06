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
	"regexp"
	"sort"
	"strings"
	"syscall"
)

const catalogSourceAnnotation = "konverter.homepage/catalog-source"
const catalogClusterAnnotation = "konverter.homepage/catalog-cluster"

var catalogPathComponent = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var catalogDigestValue = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Open each component relative to its already opened parent, without following
// symlinks, so replacement of an ancestor cannot redirect the snapshot.
func openCatalogSourceChild(parent *os.File, name string, directory bool) (*os.File, error) {
	flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
	if directory {
		flags |= syscall.O_DIRECTORY
	}
	fd, err := syscall.Openat(int(parent.Fd()), name, flags, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	info, err := f.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 ||
		(directory && !info.IsDir()) || (!directory && (!info.Mode().IsRegular() || info.Size() > catalogRecordLimit)) {
		f.Close()
		return nil, errors.New("catalog sources must be private bounded regular files and directories")
	}
	return f, nil
}

func readPublishedCatalogFile(parent *os.File, components []string) ([]byte, error) {
	current := parent
	for _, component := range components[:len(components)-1] {
		next, err := openCatalogSourceChild(current, component, true)
		if current != parent {
			current.Close()
		}
		if err != nil {
			return nil, err
		}
		current = next
	}
	if current != parent {
		defer current.Close()
	}
	f, err := openCatalogSourceChild(current, components[len(components)-1], false)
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
	fd, err := syscall.Open(b.options.StateDir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	receipts := os.NewFile(uintptr(fd), b.options.StateDir)
	defer receipts.Close()
	root, err := openCatalogSourceChild(receipts, "catalog", true)
	if err != nil {
		return err
	}
	defer root.Close()
	records := map[string]catalogRecord{}
	total, cards, scanned, directories := 0, 0, 0, 0
	var walk func(*os.File, []string) error
	walk = func(dir *os.File, path []string) error {
		directories++
		if directories > 256 || len(path) > 32 {
			return errors.New("catalog exceeds directory limit")
		}
		names, err := dir.Readdirnames(513)
		if err != nil && err != io.EOF {
			return err
		}
		scanned += len(names)
		if scanned > 512 {
			return errors.New("catalog exceeds 512 entries")
		}
		sort.Strings(names)
		for _, name := range names {
			if strings.HasPrefix(name, ".") {
				fd, err := syscall.Openat(int(dir.Fd()), name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
				if err != nil {
					return errors.New("invalid hidden catalog input")
				}
				syscall.Close(fd)
				continue
			}
			child, dirErr := openCatalogSourceChild(dir, name, true)
			if dirErr == nil {
				if !catalogPathComponent.MatchString(name) {
					child.Close()
					return errors.New("invalid catalog directory name")
				}
				err := walk(child, append(append([]string{}, path...), name))
				child.Close()
				if err != nil {
					return err
				}
				continue
			}
			if len(path) == 0 || !strings.HasSuffix(name, ".json") || !catalogPathComponent.MatchString(strings.TrimSuffix(name, ".json")) {
				return errors.New("unknown catalog source filename")
			}
			data, err := readPublishedCatalogFile(dir, []string{name})
			if err != nil {
				return err
			}
			receiptPath := append(append([]string{"receipts"}, path...), name)
			receiptData, err := readPublishedCatalogFile(receipts, receiptPath)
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
			canonical := hex.EncodeToString([]byte(record.Stack)) + ".json"
			if record.Version != 1 || record.Cluster != b.receipt.Cluster || record.Stack == "" || record.Owner == "" || record.Entries == nil ||
				len(record.Entries) > 128 ||
				strings.Join(append(append([]string{}, path...), strings.TrimSuffix(name, ".json")), "/") != record.Stack ||
				receipt.Version != 1 || !validReceiptResources(receipt.Resources) || receipt.Stack != record.Stack ||
				receipt.Owner != record.Owner || receipt.Cluster != record.Cluster ||
				(len(record.Entries) > 0 && (receipt.Uninstalling || receipt.Uninstall != nil)) {
				return errors.New("catalog source is not bound to this cluster's receipt")
			}
			if _, exists := records[canonical]; exists {
				return errors.New("duplicate catalog stack")
			}
			if len(records) >= 256 {
				return errors.New("catalog exceeds 256 records")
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
			records[canonical] = record
		}
		return nil
	}
	if err := walk(root, nil); err != nil {
		return err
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
