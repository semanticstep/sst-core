// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/semanticstep/sst-core/sst"
)

const branchDiffWorkerArgument = "--sst-explorer-branch-diff-worker"

type branchDiffRow struct {
	Flag          int    `json:"flag"`
	Subject       string `json:"subject"`
	Predicate     string `json:"predicate"`
	Object        string `json:"object"`
	SubjectStatus string `json:"subjectStatus,omitempty"`
	Pairable      bool   `json:"pairable,omitempty"`
}

type branchDiffRows struct {
	Transaction string          `json:"transactionId"`
	From        branchDiffTip   `json:"from"`
	To          branchDiffTip   `json:"to"`
	Graph       branchDiffGraph `json:"graph"`
	Rows        []branchDiffRow `json:"rows"`
}

func init() {
	if len(os.Args) != 2 || os.Args[1] != branchDiffWorkerArgument {
		return
	}
	runtime.GOMAXPROCS(2)
	debug.SetMemoryLimit(256 << 20)
	if err := writeBranchDiff(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// Inspect complete snapshots before filtering or pagination. Changed rows alone
// cannot distinguish a new Subject from a new property on an existing Subject.
// Anonymous labels depend on core alignment, so keep their display conservative.
func branchDiffSubjectProperties(content []byte, changed map[string]bool) (map[string]map[string]int, error) {
	graph, err := sst.SstRead(bufio.NewReader(bytes.NewReader(content)), sst.SubjectTriplexMode)
	if err != nil {
		return nil, err
	}
	defer graph.Stage().Close()
	result := map[string]map[string]int{}
	err = graph.ForAllIBNodes(func(node sst.IBNode) error {
		if !node.IsIRINode() || !changed[":"+node.Fragment()] {
			return nil
		}
		properties := map[string]int{}
		err := node.ForAll(func(_ int, subject, predicate sst.IBNode, _ sst.Term) error {
			if subject != node {
				return nil
			}
			text := "<" + predicate.IRI().String() + ">"
			if predicate.OwningGraph().IRI() == graph.IRI() {
				text = ":" + predicate.Fragment()
			} else if prefix, ok := sst.NamespaceToPrefix(predicate.OwningGraph().IRI().String()); ok {
				text = prefix + ":" + predicate.Fragment()
			}
			properties[text]++
			return nil
		})
		if len(properties) != 0 {
			result[":"+node.Fragment()] = properties
		}
		return err
	})
	return result, err
}

func annotateBranchDiffRows(rows []branchDiffRow, from, to map[string]map[string]int) {
	type propertyKey struct{ subject, predicate string }
	counts := map[propertyKey][2]int{}
	for _, row := range rows {
		key := propertyKey{row.Subject, row.Predicate}
		count := counts[key]
		if row.Flag > 0 {
			count[1]++
		} else {
			count[0]++
		}
		counts[key] = count
	}
	for i := range rows {
		row := &rows[i]
		left, right := from[row.Subject], to[row.Subject]
		if left == nil && right != nil {
			row.SubjectStatus = "added"
		}
		if left != nil && right == nil {
			row.SubjectStatus = "removed"
		}
		row.Pairable = left[row.Predicate] == 1 && right[row.Predicate] == 1 && counts[propertyKey{row.Subject, row.Predicate}] == [2]int{1, 1}
	}
}

func writeBranchDiff(input io.Reader, output io.Writer) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("cannot compare SST snapshots: %v", value)
		}
	}()
	var lengths [2]uint64
	if err := binary.Read(input, binary.LittleEndian, &lengths); err != nil {
		return err
	}
	if lengths[0] == 0 || lengths[1] == 0 || lengths[0] > branchDiffSSTLimit || lengths[1] > branchDiffSSTLimit {
		return errors.New("invalid or oversized Diff input")
	}
	a, b := make([]byte, int(lengths[0])), make([]byte, int(lengths[1]))
	if _, err := io.ReadFull(input, a); err != nil {
		return err
	}
	if _, err := io.ReadFull(input, b); err != nil {
		return err
	}
	if inspectionNamedGraphIRI(a) == "" || inspectionNamedGraphIRI(a) != inspectionNamedGraphIRI(b) {
		return errors.New("Diff requires the same NamedGraph IRI")
	}
	rows, err := sst.SstDiffWrite(bufio.NewReader(bytes.NewReader(a)), bufio.NewReader(bytes.NewReader(b)), io.Discard, true)
	if err != nil {
		return fmt.Errorf("cannot compare SST snapshots (historical encodings may require Repository upgrade): %w", err)
	}
	result := make([]branchDiffRow, 0)
	var subject, predicate string
	for _, row := range rows {
		// Core display rows can omit repeated subjects and predicates. Restore
		// complete values before filtering, paging, exporting, or copying a cell.
		if row.Sub != "" {
			subject = row.Sub
		}
		if row.Pred != "" {
			predicate = row.Pred
		}
		if row.Flag == sst.TripleEqual {
			continue
		}
		// Revision-aware import changes come from the pinned DatasetRevisions,
		// not the SST headers, which carry IRIs but no import Revision Hashes.
		if predicate == "owl:imports" || predicate == "<http://www.w3.org/2002/07/owl#imports>" || predicate == "http://www.w3.org/2002/07/owl#imports" {
			continue
		}
		result = append(result, branchDiffRow{Flag: int(row.Flag), Subject: subject, Predicate: predicate, Object: row.Obj})
		if len(result) > 100000 {
			return errors.New("Diff exceeds the 100000 changed-Triple online limit")
		}
	}
	if len(result) != 0 {
		changed := make(map[string]bool)
		for _, row := range result {
			changed[row.Subject] = true
		}
		fromProperties, err := branchDiffSubjectProperties(a, changed)
		if err != nil {
			return err
		}
		toProperties, err := branchDiffSubjectProperties(b, changed)
		if err != nil {
			return err
		}
		annotateBranchDiffRows(result, fromProperties, toProperties)
	}
	sort.SliceStable(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Subject != b.Subject {
			return a.Subject < b.Subject
		}
		if a.Predicate != b.Predicate {
			return a.Predicate < b.Predicate
		}
		if a.Object != b.Object {
			return a.Object < b.Object
		}
		return a.Flag < b.Flag
	})
	return json.NewEncoder(&ttlWriter{writer: output, remaining: 16 << 20}).Encode(result)
}

func renderBranchDiff(ctx context.Context, a, b []byte) ([]branchDiffRow, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, path, branchDiffWorkerArgument)
	configureTTLWorker(command)
	command.WaitDelay = 2 * time.Second
	pipe, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer pipe.Close()
	output, stderr := &ttlBuffer{limit: 16 << 20}, &ttlBuffer{limit: 8192, discard: true}
	command.Stdout, command.Stderr = output, stderr
	if err := command.Start(); err != nil {
		return nil, err
	}
	cleanup, err := limitTTLWorker(command.Process)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, err
	}
	defer cleanup()
	var header bytes.Buffer
	_ = binary.Write(&header, binary.LittleEndian, [2]uint64{uint64(len(a)), uint64(len(b))})
	_, inputErr := io.Copy(pipe, io.MultiReader(&header, bytes.NewReader(a), bytes.NewReader(b)))
	_ = pipe.Close()
	err = command.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = "Diff stopped or exceeded its resource limit"
		}
		return nil, errors.New(message)
	}
	if inputErr != nil {
		return nil, inputErr
	}
	var rows []branchDiffRow
	if err := json.Unmarshal(output.Bytes(), &rows); err != nil {
		return nil, fmt.Errorf("invalid Diff worker output: %w", err)
	}
	return rows, nil
}

func writeBranchDiffRows(w http.ResponseWriter, r *http.Request, result *branchDiffRows) {
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="dataset-branch-diff.json"`)
		writeJSON(w, result)
		return
	}
	offset, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if r.URL.Query().Get("offset") == "" {
		offset, err = 0, nil
	}
	filter := r.URL.Query().Get("filter")
	if err != nil || offset < 0 || filter != "" && filter != "added" && filter != "removed" {
		writeError(w, http.StatusBadRequest, errors.New("invalid Diff page or filter"))
		return
	}
	rows := make([]branchDiffRow, 0, 200)
	var added, removed, filtered int
	var previousSubject, nextSubject string
	for _, row := range result.Rows {
		if row.Flag > 0 {
			added++
		} else {
			removed++
		}
		if filter == "added" && row.Flag < 0 || filter == "removed" && row.Flag > 0 {
			continue
		}
		if filtered == offset-1 {
			previousSubject = row.Subject
		}
		if filtered == offset+200 {
			nextSubject = row.Subject
		}
		if filtered >= offset && len(rows) < 200 {
			rows = append(rows, row)
		}
		filtered++
	}
	next := 0
	if offset+len(rows) < filtered {
		next = offset + len(rows)
	}
	continuedBefore := len(rows) != 0 && previousSubject == rows[0].Subject
	continuedAfter := len(rows) != 0 && nextSubject == rows[len(rows)-1].Subject
	writeJSON(w, map[string]any{"transactionId": result.Transaction, "from": result.From, "to": result.To, "graph": result.Graph, "rows": rows, "added": added, "removed": removed, "nextOffset": next, "total": filtered, "continuedBefore": continuedBefore, "continuedAfter": continuedAfter})
}
