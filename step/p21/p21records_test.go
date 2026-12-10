// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/qau"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestRecords returns records for graph that tests fill with set and setMembers.
func newTestRecords(graph sst.NamedGraph) *rawRecords {
	r := newRawRecords(graph, 0, 0)
	r.index = make(map[sst.IBNode]int32)
	return r
}

// set gives node a record with raw's name and values.
func (r *rawRecords) set(node sst.IBNode, raw rawInstance) {
	if idx, found := r.index[node]; found {
		r.list[idx].rawInstance = raw
		return
	}
	r.index[node] = int32(len(r.list))
	r.list = append(r.list, rawRecord{node: node, rawInstance: raw})
}

// setMembers makes node a complex instance of the given member records.
func (r *rawRecords) setMembers(node sst.IBNode, members ...sst.IBNode) {
	idx, found := r.index[node]
	if !found {
		idx = int32(len(r.list))
		r.index[node] = idx
		r.list = append(r.list, rawRecord{node: node, rawInstance: rawInstance{name: "COMPLEX"}})
	}
	r.list[idx].rare().members = members
	for _, member := range members {
		if i, found := r.index[member]; found {
			r.list[i].member = true
			r.list[i].entity = &rawEntity{name: r.list[i].name}
		}
	}
}

func newRawList(members ...interface{}) *rawList {
	return &rawList{members: members}
}

func newTestConversionParameters(t testing.TB) *conversionParameters {
	graph := newTestGraph(t)
	return newConversionParameters(graph, newTestRecords(graph))
}

// setMemberEntity makes node's record a complex-instance member of an entity with the given mapping.
func (r *rawRecords) setMemberEntity(node sst.IBNode, mapping entityMapping) {
	idx, found := r.index[node]
	if !found {
		r.set(node, rawInstance{name: mapping.name})
		idx = r.index[node]
	}
	r.list[idx].member = true
	r.list[idx].entity = &rawEntity{name: mapping.name, mapping: mapping}
}

func parseRecords(t *testing.T, data string) (sst.NamedGraph, *rawRecords) {
	t.Helper()
	graph, records, err := parseRaw(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;\n", "DATA;\n"+data, 1))), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	records.buildIndex()
	return graph, records
}

func instanceNode(records *rawRecords, number int) sst.IBNode {
	return records.list[records.byNumber[number]-1].node
}

func TestParseRawRejectsInstanceDefinedTwiceAsTheSameEntity(t *testing.T) {
	var messages []string
	source := strings.Replace(minimalP21, "DATA;\n", "DATA;\n#12=PRODUCT('a','a','',());\n#12=PRODUCT('b','b','',());\n", 1)

	graph, _, err := parseRaw(bufio.NewReader(strings.NewReader(source)), errorReporterFunc(func(v ...interface{}) {
		messages = append(messages, fmt.Sprint(v...))
	}))
	t.Cleanup(graph.Stage().Close)

	require.ErrorIs(t, err, ErrParsingFailed)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0], "#12 is defined twice as PRODUCT")
}

func TestParseRawKeepsLastValuesOfInstanceRedefinedAsAnotherEntity(t *testing.T) {
	_, records := parseRecords(t, "#1=A(#3);\n#1=B(#4);\n#3=C();\n#4=C();\n")
	cp := newConversionParameters(records.graph, records)

	values := records.get(instanceNode(records, 1))
	assert.Equal(t, "B", values.name)
	assert.Equal(t, []interface{}{instanceNode(records, 4)}, values.MixedValues)
	assert.True(t, records.referencesStale, "replaced values make the parser's reference list stale")
	assert.Equal(t, []sst.IBNode{instanceNode(records, 1)}, cp.rawNodesReferencing(instanceNode(records, 4)))
	assert.Empty(t, cp.rawNodesReferencing(instanceNode(records, 3)), "the replaced values reference nothing")
}

func TestRawNodesReferencingUsesParsedReferences(t *testing.T) {
	_, records := parseRecords(t, "#1=A(#2,(#2,#3));\n#2=B();\n#3=C(#2);\n")
	cp := newConversionParameters(records.graph, records)

	assert.False(t, records.referencesStale)
	assert.ElementsMatch(t, []sst.IBNode{instanceNode(records, 1), instanceNode(records, 3)}, cp.rawNodesReferencing(instanceNode(records, 2)),
		"each referencing record is listed once, references inside aggregates included")
	assert.Equal(t, []sst.IBNode{instanceNode(records, 1)}, cp.rawNodesReferencing(instanceNode(records, 3)))
	assert.Empty(t, cp.rawNodesReferencing(instanceNode(records, 1)))
	assert.Nil(t, cp.rawReferenceIndex, "the parsed references answer without building the map")
}

func TestImportNamesGlobalUnitsOfComplexUnitInstances(t *testing.T) {
	source := strings.Replace(minimalP21, "DATA;\n", `DATA;
#61=(MASS_UNIT()NAMED_UNIT(*)SI_UNIT(.KILO.,.GRAM.));
#62=(LENGTH_UNIT()NAMED_UNIT(*)SI_UNIT($,.METRE.));
#67=(GEOMETRIC_REPRESENTATION_CONTEXT(3)GLOBAL_UNIT_ASSIGNED_CONTEXT((#61,#62))REPRESENTATION_CONTEXT('c','d'));
`, 1)
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	foundKilogram := false
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		for _, unit := range node.GetObjects(rep.GlobalUnit) {
			if unitNode, ok := unit.(sst.IBNode); ok && unitNode.Is(qau.Kilogram) {
				foundKilogram = true
			}
		}
		return nil
	}))
	assert.True(t, foundKilogram, "a mass unit is named by its SI_UNIT member's prefix and name")
}
