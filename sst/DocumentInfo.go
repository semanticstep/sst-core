// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	bolt "go.etcd.io/bbolt"
)

// DocumentInfo represents metadata information of a stored document.
type DocumentInfo struct {
	Hash            Hash           `json:"id"`
	MIMEType        string         `json:"mime_type"`
	Author          string         `json:"author"`
	Timestamp       time.Time      `json:"timestamp"`
	Size            int64          `json:"size"`
	Classifications map[string]IRI `json:"classifications,omitempty"`
}

const documentInfoBucket = "document_info"

// writeDocumentInfo stores document info into a sub-bucket under the full hash key.
func writeDocumentInfo(db *bolt.DB, hash Hash, info *DocumentInfo) error {
	key := hash.String()

	return db.Update(func(tx *bolt.Tx) error {
		root, err := tx.CreateBucketIfNotExists([]byte(documentInfoBucket))
		if err != nil {
			return fmt.Errorf("failed to create document info root bucket: %w", err)
		}

		sub, err := root.CreateBucketIfNotExists([]byte(key))
		if err != nil {
			return fmt.Errorf("failed to create document info sub-bucket: %w", err)
		}

		if err := sub.Put([]byte("mime_type"), []byte(info.MIMEType)); err != nil {
			return err
		}
		if err := sub.Put([]byte("author"), []byte(info.Author)); err != nil {
			return err
		}
		if err := sub.Put([]byte("timestamp"), []byte(info.Timestamp.UTC().Format(time.RFC3339))); err != nil {
			return err
		}

		return nil
	})
}

// ReadDocumentInfo retrieves document info from the sub-bucket under the full hash key.
func readDocumentInfo(db *bolt.DB, hash Hash) (*DocumentInfo, error) {
	key := hash.String()
	var info DocumentInfo

	err := db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket([]byte(documentInfoBucket))
		if root == nil {
			return fmt.Errorf("document info root bucket not found")
		}

		sub := root.Bucket([]byte(key))
		if sub == nil {
			return fmt.Errorf("no document info found for hash: %s", key)
		}

		classifications, err := readDocumentClassifications(sub)
		if err != nil {
			return err
		}
		info.Classifications = classifications
		info.Hash = hash
		info.MIMEType = string(sub.Get([]byte("mime_type")))
		info.Author = string(sub.Get([]byte("author")))

		timestampStr := string(sub.Get([]byte("timestamp")))
		t, err := time.Parse(time.RFC3339, timestampStr)
		if err != nil {
			return fmt.Errorf("failed to parse document info timestamp: %w", err)
		}
		info.Timestamp = t.UTC()

		return nil
	})
	if err != nil {
		return nil, err
	}

	return &info, nil
}

var documentClassificationKey = regexp.MustCompile(`^classification[1-9][0-9]*$`)

func validDocumentClassIRI(iri IRI) bool {
	s := string(iri)
	u, err := url.Parse(s)
	return err == nil && u.IsAbs() && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`<>"{}|^`+"`"+`\`, r)
	}) < 0
}

func validateDocumentClassifications(updates map[string]IRI) error {
	for key, value := range updates {
		if !documentClassificationKey.MatchString(key) {
			return wrapError(fmt.Errorf("invalid classification key %q", key))
		}
		if value != "" && !validDocumentClassIRI(value) {
			return wrapError(fmt.Errorf("invalid class IRI %q", value))
		}
	}
	return nil
}

func encodeDocumentClassifications(updates map[string]IRI) (map[string][]byte, error) {
	if err := validateDocumentClassifications(updates); err != nil {
		return nil, err
	}
	encoded := make(map[string][]byte, len(updates))
	for key, value := range updates {
		if value == "" {
			encoded[key] = nil
		} else {
			encoded[key] = []byte(value)
		}
	}
	return encoded, nil
}

func readDocumentClassifications(sub *bolt.Bucket) (map[string]IRI, error) {
	var result map[string]IRI
	cursor := sub.Cursor()
	prefix := []byte("classification")
	for key, value := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, value = cursor.Next() {
		if !documentClassificationKey.Match(key) {
			continue
		}
		classification := IRI(value)
		if !validDocumentClassIRI(classification) {
			return nil, wrapError(fmt.Errorf("invalid document classification %q: invalid class IRI %q", key, classification))
		}
		if result == nil {
			result = make(map[string]IRI)
		}
		result[string(key)] = classification
	}
	return result, nil
}
