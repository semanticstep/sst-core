// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

// inspectionSummaryPageBudget bounds all Dataset and DatasetRevision scans in one page.
const inspectionSummaryPageBudget = 100000

// readInspectionDatasetIRI derives identity from the Dataset record or the default SST header.
func readInspectionDatasetIRI(root string, key []byte, bucket *bbolt.Bucket) string {
	if bucket == nil {
		return ""
	}
	if root == "ds" {
		if iri := bucket.Get([]byte{3}); len(iri) != 0 {
			return strings.ToValidUTF8(string(iri[:min(len(iri), 64<<10)]), "\uFFFD")
		}
		id, err := uuid.FromBytes(key)
		if err == nil && id.Version() == 4 {
			return id.URN()
		}
	}
	if root == "dsr" {
		graphs := bucket.Tx().Bucket([]byte("ngr"))
		if hash := bucket.Get([]byte{0}); graphs != nil && len(hash) == 32 {
			return readInspectionNamedGraphIRI(graphs.Get(hash))
		}
	}
	return ""
}

// readInspectionDatasetReference resolves one stored reference within the same read transaction.
func readInspectionDatasetReference(ctx context.Context, dataset *bbolt.Bucket, key, value []byte) *bboltproto.InspectionSummary {
	result := &bboltproto.InspectionSummary{ReferenceType: "unknown"}
	if len(key) == 1 && key[0] == 3 {
		result.ReferenceType = "dataset_iri"
		return result
	}
	if len(key) > 1 && key[0] == 0 {
		result.ReferenceType = "branch"
		result.ReferenceName = strings.ToValidUTF8(string(key[1:]), "\uFFFD")
	} else if len(key) == 33 && key[0] == 2 {
		result.ReferenceType = "unnamed"
	} else {
		result.Message = "Unrecognized Dataset record"
		return result
	}
	if len(value) != 32 {
		result.Message = "Invalid Commit reference"
		return result
	}
	result.ReferencedCommit = bytes.Clone(value)
	commits := dataset.Tx().Bucket([]byte("c"))
	if commits != nil {
		budget := 0
		if summary := readInspectionSummary(ctx, "c", value, commits.Bucket(value), &budget); summary != nil {
			result.Message, result.Author, result.Timestamp = summary.Message, summary.Author, summary.Timestamp
			result.Truncated = summary.Truncated
			return result
		}
	}
	result.Message = "Referenced Commit is missing"
	return result
}

// readInspectionNamedGraphIRI reads only the SST header and its first length-prefixed string.
// Truncated, invalid, or oversized headers produce an empty result.
func readInspectionNamedGraphIRI(value []byte) string {
	const magic = "SST-1.0\x00"
	if !bytes.HasPrefix(value, []byte(magic)) {
		return ""
	}
	length, size := binary.Uvarint(value[len(magic):])
	if size <= 0 || length > 64<<10 || length > uint64(len(value)-len(magic)-size) {
		return ""
	}
	iri := value[len(magic)+size : len(magic)+size+int(length)]
	if !utf8.Valid(iri) {
		return ""
	}
	return string(iri)
}

// readInspectionSummary reads bounded metadata within the supplied Bucket's read transaction.
// Missing or malformed fields remain empty.
// Counts are lower bounds when the per-object or page scan budget is exhausted.
func readInspectionSummary(ctx context.Context, root string, keyBytes []byte, bucket *bbolt.Bucket, budget *int) *bboltproto.InspectionSummary {
	if bucket == nil {
		return nil
	}
	summary := &bboltproto.InspectionSummary{}
	text := func(value []byte) string {
		if len(value) > 1024 {
			summary.Truncated = true
			value = value[:1024]
		}
		return strings.ToValidUTF8(string(value), "\uFFFD")
	}
	field := func(key string) string { return text(bucket.Get([]byte(key))) }
	switch root {
	case "c":
		summary.Message = field("message")
		author := bucket.Get([]byte("author"))
		if len(author) >= 8 {
			summary.Author = text(author[:len(author)-8])
			if seconds, valid := inspectionCommitTime(bucket); valid {
				summary.Timestamp = time.Unix(seconds, 0).UTC().Format(time.RFC3339)
			}
		}
	case "log":
		summary.Operation, summary.Timestamp = field("type"), field("timestamp")
		parts := make([]string, 0, 8)
		for _, key := range []string{"message", "author", "dataset", "branch", "commit_id", "file_name", "hash"} {
			if value := field(key); value != "" {
				parts = append(parts, key+"="+value)
			}
		}
		summary.Details = text([]byte(strings.Join(parts, " · ")))
	case "ds", "dsr":
		summary.DatasetIri = readInspectionDatasetIRI(root, keyBytes, bucket)
		if root == "dsr" {
			if hash := bucket.Get([]byte{0}); len(hash) == 32 {
				summary.DefaultNamedGraphRevision = bytes.Clone(hash)
			}
		}
		cursor := bucket.Cursor()
		key, value := cursor.First()
		if root == "ds" {
			key, value = cursor.Seek([]byte{0})
		}
		for scanned := 0; key != nil; key, value = cursor.Next() {
			if root == "ds" && key[0] != 0 {
				break
			}
			if ctx.Err() != nil || scanned >= 10000 || *budget <= 0 {
				summary.Truncated = true
				return summary
			}
			scanned++
			*budget -= 1
			if value == nil {
				continue
			}
			if root == "ds" && len(key) > 1 {
				if len(summary.Branches) == 32 {
					summary.Truncated = true
					return summary
				}
				summary.Branches = append(summary.Branches, text(key[1:]))
			}
			if root == "dsr" && len(key) == 17 {
				switch key[0] {
				case 0:
					summary.DirectImportCount++
				case 1:
					summary.NamedGraphIndexCount++
				}
			}
		}
		summary.CountsComplete = true
	default:
		return nil
	}
	return summary
}
