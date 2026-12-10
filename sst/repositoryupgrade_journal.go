// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"go.etcd.io/bbolt"
)

var (
	upgradeJobsBucket    = []byte("jobs")
	upgradePendingBucket = []byte("pending")
)

// upgradePublication is flushed outside the main database before its transaction
// commits. Recovery checks both the transaction ID and the resulting core bytes.
type upgradePublication struct {
	TransactionID uint64                  `json:"transaction_id"`
	CoreHash      Hash                    `json:"core_hash"`
	Status        RepositoryUpgradeStatus `json:"status"`
}

// upgradeStore serializes short-lived handles so maintenance never adds another
// database handle to the public Repository lifecycle. Reads do not create files.
func (r *localFullRepository) upgradeStore(write bool, action func(*bbolt.Tx) error) (returnErr error) {
	r.upgrade.storeMu.Lock()
	defer r.upgrade.storeMu.Unlock()
	path := filepath.Join(r.config.repositoryDir, repositoryMaintenanceDirectory, "state.db")
	if write {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
	} else if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: 2 * time.Second, ReadOnly: !write})
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, db.Close()) }()
	if write {
		return db.Update(action)
	}
	return db.View(action)
}

func (r *localFullRepository) readUpgradeStatus(jobID string) (RepositoryUpgradeStatus, error) {
	var status RepositoryUpgradeStatus
	err := r.upgradeStore(false, func(tx *bbolt.Tx) error {
		jobs := tx.Bucket(upgradeJobsBucket)
		if jobs == nil {
			return nil
		}
		key := []byte(jobID)
		if jobID == "" {
			key = jobs.Get([]byte("latest"))
		}
		data := jobs.Get(key)
		if data == nil {
			return nil
		}
		return json.Unmarshal(data, &status)
	})
	if err == nil && status.JobID == "" {
		err = ErrRepositoryUpgradeJobNotFound
	}
	return status, err
}

func writeUpgradeStatus(tx *bbolt.Tx, status RepositoryUpgradeStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	jobs, err := tx.CreateBucketIfNotExists(upgradeJobsBucket)
	if err != nil {
		return err
	}
	if err := jobs.Put([]byte(status.JobID), data); err != nil {
		return err
	}
	return jobs.Put([]byte("latest"), []byte(status.JobID))
}

func (r *localFullRepository) saveUpgradeStatus(status RepositoryUpgradeStatus) error {
	if r.upgrade.fault != nil {
		if err := r.upgrade.fault("saving-status"); err != nil {
			return err
		}
	}
	return r.upgradeStore(true, func(tx *bbolt.Tx) error { return writeUpgradeStatus(tx, status) })
}

// Migrate all old reports and retired identities durably before deleting the
// legacy Bucket. An interruption before deletion safely repeats the copy.
func (r *localFullRepository) migrateUpgradeJournal() error {
	legacyKey := []byte("sst_maintenance")
	var exists bool
	if err := r.db.View(func(tx *bbolt.Tx) error {
		exists = tx.Bucket(legacyKey) != nil
		return nil
	}); err != nil || !exists {
		return err
	}
	return r.db.Update(func(live *bbolt.Tx) error {
		if err := r.upgradeStore(true, func(tx *bbolt.Tx) error {
			jobs, err := tx.CreateBucketIfNotExists(upgradeJobsBucket)
			if err != nil {
				return err
			}
			return copyUpgradeBucket(context.Background(), live.Bucket(legacyKey), jobs, nil)
		}); err != nil {
			return err
		}
		return live.DeleteBucket(legacyKey)
	})
}

// Pending retired identities remain invisible to Commit until publication is
// confirmed. Snapshot activation also retires objects omitted from its mapping.
func (r *localFullRepository) prepareUpgradePublication(ctx context.Context, live, prepared *bbolt.Tx, snapshot bool) error {
	return r.upgradeStore(true, func(tx *bbolt.Tx) error {
		if tx.Bucket(upgradePendingBucket) != nil {
			return wrapError(fmt.Errorf("%w: unresolved upgrade publication", ErrRepositoryMaintenance))
		}
		pending, err := tx.CreateBucket(upgradePendingBucket)
		if err != nil {
			return err
		}
		for _, kind := range []string{"ngr", "dsr", "c"} {
			retired, err := pending.CreateBucket([]byte("retired_" + kind))
			if err != nil {
				return err
			}
			source := prepared.Bucket(upgradeMapBucket(kind))
			if snapshot {
				source = live.Bucket([]byte(kind))
			}
			if source == nil {
				continue
			}
			current := prepared.Bucket([]byte(kind))
			if err := source.ForEach(func(old, updated []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if current != nil && (current.Get(old) != nil || current.Bucket(old) != nil) {
					return nil
				}
				if snapshot {
					updated = zeroHash[:]
				} else if bytes.Equal(old, updated) {
					return nil
				}
				return retired.Put(old, updated)
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Fingerprint the logical core, including Bucket boundaries and sequences, so
// rollback followed by an unrelated transaction cannot confirm publication.
func upgradeCoreHash(ctx context.Context, tx *bbolt.Tx) (Hash, error) {
	digest := sha256.New()
	write := func(data []byte) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(data)))
		_, _ = digest.Write(size[:])
		_, _ = digest.Write(data)
	}
	var walk func(*bbolt.Bucket) error
	walk = func(bucket *bbolt.Bucket) error {
		var sequence [8]byte
		binary.BigEndian.PutUint64(sequence[:], bucket.Sequence())
		write(sequence[:])
		if err := bucket.ForEach(func(key, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			write(key)
			if value == nil {
				write([]byte{0})
				return walk(bucket.Bucket(key))
			}
			write([]byte{1})
			write(value)
			return nil
		}); err != nil {
			return err
		}
		write([]byte{2})
		return nil
	}
	for _, name := range append(append([][]byte{}, upgradeCoreBuckets...), keyDatasetLog) {
		write(name)
		if bucket := tx.Bucket(name); bucket != nil {
			write([]byte{1})
			if err := walk(bucket); err != nil {
				return zeroHash, err
			}
		} else {
			write([]byte{0})
		}
	}
	return BytesToHash(digest.Sum(nil)), nil
}

func (r *localFullRepository) markUpgradePublication(ctx context.Context, live *bbolt.Tx, status RepositoryUpgradeStatus) error {
	coreHash, err := upgradeCoreHash(ctx, live)
	if err != nil {
		return err
	}
	data, err := json.Marshal(upgradePublication{TransactionID: uint64(live.ID()), CoreHash: coreHash, Status: status})
	if err != nil {
		return err
	}
	return r.upgradeStore(true, func(tx *bbolt.Tx) error {
		pending := tx.Bucket(upgradePendingBucket)
		if pending == nil {
			return wrapError(fmt.Errorf("%w: pending upgrade journal is missing", ErrInvalidRepositoryUpgrade))
		}
		return pending.Put([]byte("publication"), data)
	})
}

// Resolve after either commit or rollback, and before serving business requests
// on restart. The pending journal survives any failure to finalize it.
func (r *localFullRepository) resolveUpgradePublication() (bool, error) {
	var publication upgradePublication
	var pending bool
	err := r.upgradeStore(false, func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(upgradePendingBucket)
		pending = bucket != nil
		if pending && bucket.Get([]byte("publication")) != nil {
			if err := json.Unmarshal(bucket.Get([]byte("publication")), &publication); err != nil {
				return err
			}
			if publication.TransactionID == 0 || publication.Status.JobID == "" || !publication.Status.Committed {
				return wrapError(fmt.Errorf("%w: invalid upgrade publication journal", ErrInvalidRepositoryUpgrade))
			}
		}
		return nil
	})
	if err != nil || !pending {
		return false, err
	}
	var committed bool
	if publication.TransactionID != 0 {
		err = r.db.View(func(tx *bbolt.Tx) error {
			if uint64(tx.ID()) < publication.TransactionID {
				return nil
			}
			coreHash, err := upgradeCoreHash(context.Background(), tx)
			if err != nil {
				return err
			}
			if coreHash != publication.CoreHash {
				return wrapError(fmt.Errorf("%w: pending upgrade publication does not match Repository core", ErrInvalidRepositoryUpgrade))
			}
			committed = true
			return nil
		})
		if err != nil {
			return false, err
		}
	}
	err = r.upgradeStore(true, func(tx *bbolt.Tx) error {
		if committed {
			jobs, err := tx.CreateBucketIfNotExists(upgradeJobsBucket)
			if err != nil {
				return err
			}
			if err := copyUpgradeBucket(context.Background(), tx.Bucket(upgradePendingBucket), jobs, nil); err != nil {
				return err
			}
			if err := jobs.Delete([]byte("publication")); err != nil {
				return err
			}
			if err := writeUpgradeStatus(tx, publication.Status); err != nil {
				return err
			}
		}
		return tx.DeleteBucket(upgradePendingBucket)
	})
	return committed, err
}
