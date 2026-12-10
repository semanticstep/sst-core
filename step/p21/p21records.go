// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"iter"
	"slices"
	"strconv"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/ssmeta"
)

// The parser reads the DATA sections into rawRecords: one per STEP instance and one per member of a
// complex instance. Attribute values are held in rawInstance.MixedValues as one of:
//   - sst.String, sst.Double or sst.Integer for a string, real, integer or binary,
//   - sst.IBNode for an instance reference, or for the ssmeta node standing for $, * or ()
//   - *rawList for a non-empty aggregate or a typed parameter,
//   - *rawEnum for an enumeration value.
//
// A typed parameter's list starts with the *rawDefinedType of each nested type, then holds the value.

// rawEntity is one entity name of the file, shared by all its instances.
type rawEntity struct {
	name    string
	mapping entityMapping // set in pass 2; ontologyObject is nil for an unmapped entity

	// Set in pass 2: whether the mapped class is a dummy STEP IR class, or an enumeration class.
	dummy, enumeration bool
}

type rawEnum struct {
	name string
}

type rawDefinedType struct {
	name string
}

// rawList is a non-empty aggregate, or a typed parameter.
type rawList struct {
	members []interface{}
}

// rawRecord is one STEP instance, or one member of a complex instance.
type rawRecord struct {
	node sst.IBNode
	// rawInstance holds the entity name and the attribute values. An instance only referenced has no name.
	// One defined more than once keeps the name of its last definition and its last non-empty values.
	rawInstance
	entity *rawEntity // a simple instance's first entity, or a complex-instance member's entity
	named  *rawEntity // the entity whose name the record carries
	*rawRecordRare
	member       bool  // a member of a complex instance
	lastReferrer int32 // record index plus one of the last record found referencing this one
}

// rawRecordRare holds what few records have, apart to keep every rawRecord small.
type rawRecordRare struct {
	extra   []*rawEntity // a simple instance's further entities, when it is defined again
	members []sst.IBNode // a complex instance's member nodes
}

func (rec *rawRecord) rare() *rawRecordRare {
	if rec.rawRecordRare == nil {
		rec.rawRecordRare = new(rawRecordRare)
	}
	return rec.rawRecordRare
}

func (rec *rawRecord) extraEntities() []*rawEntity {
	if rec.rawRecordRare == nil {
		return nil
	}
	return rec.extra
}

func (rec *rawRecord) memberNodes() []sst.IBNode {
	if rec.rawRecordRare == nil {
		return nil
	}
	return rec.members
}

// rawReference is a record whose values reference another record.
type rawReference struct {
	target, owner int32
}

// keyword is one keyword of the file, which names an entity or a defined type depending on where it stands.
type keyword struct {
	name        string
	entity      *rawEntity
	definedType *rawDefinedType
}

// rawRecords holds the parsed DATA sections. The record nodes live in the graph being imported.
type rawRecords struct {
	graph    sst.NamedGraph
	list     []rawRecord
	index    map[sst.IBNode]int32 // record node -> index into list, for records with a name
	unnamed  map[sst.IBNode]int32 // the same for instances only referenced
	entities []*rawEntity         // in order of first use

	// The parser lists each record referencing another once; stale once a record's values are
	// replaced by a later definition, and not tracked for records made otherwise.
	references        []rawReference
	referencesTracked bool
	referencesStale   bool
	referrerStart     []int32 // record index -> start of its referrers in referrers
	referrers         []sst.IBNode

	// Instance numbers up to maxDense index byNumber, which holds the record index plus one.
	byNumber      []int32
	byLargeNumber map[int64]int32
	maxDense      int64

	keywords map[string]*keyword
	enums    map[string]*rawEnum

	indeterminate, derived, emptyAggregate sst.IBNode

	values []interface{} // shared backing store for MixedValues and rawList members
	lists  []rawList     // shared backing store for rawLists
}

// largestDenseInstance bounds the instance numbers indexed densely: a file needs a few bytes per
// instance, so its size bounds the numbers of a file numbered without gaps.
func newRawRecords(graph sst.NamedGraph, largestDenseInstance int, expectedInstances int) *rawRecords {
	r := &rawRecords{
		graph:    graph,
		list:     make([]rawRecord, 0, expectedInstances),
		maxDense: int64(largestDenseInstance),
		keywords: make(map[string]*keyword),
		enums:    make(map[string]*rawEnum),
	}
	stage := graph.Stage()
	r.indeterminate = stageVocabularyElement(stage, ssmeta.IndeterminateValue)
	r.derived = stageVocabularyElement(stage, ssmeta.DerivedValue)
	r.emptyAggregate = stageVocabularyElement(stage, ssmeta.EmptyAgggregateValue)
	return r
}

func stageVocabularyElement(stage sst.Stage, e sst.Elementer) sst.IBNode {
	node, err := stage.IBNodeByVocabulary(e)
	if err != nil {
		panic(err)
	}
	return node
}

// instance returns the record index for an instance number, creating the record and its node on first use.
func (r *rawRecords) instance(number int64) int32 {
	if number >= 0 && number <= r.maxDense {
		if number >= int64(len(r.byNumber)) {
			size := max(number+1, min(2*int64(len(r.byNumber)), r.maxDense+1), 1024)
			r.byNumber = slices.Grow(r.byNumber, int(size)-len(r.byNumber))[:size]
		}
		if idx := r.byNumber[number]; idx > 0 {
			return idx - 1
		}
		idx := r.newRecord()
		r.byNumber[number] = idx + 1
		return idx
	}
	if idx, found := r.byLargeNumber[number]; found {
		return idx
	}
	if r.byLargeNumber == nil {
		r.byLargeNumber = make(map[int64]int32)
	}
	idx := r.newRecord()
	r.byLargeNumber[number] = idx
	return idx
}

func (r *rawRecords) newRecord() int32 {
	idx := int32(len(r.list))
	r.list = append(r.list, rawRecord{node: r.graph.CreateIRINode("")})
	return idx
}

func (r *rawRecords) keyword(text []byte) *keyword {
	if kw, found := r.keywords[string(text)]; found {
		return kw
	}
	name := stripEmbeddedWhitespace(text)
	kw, found := r.keywords[name]
	if !found {
		kw = &keyword{name: name}
		r.keywords[name] = kw
	}
	r.keywords[string(text)] = kw
	return kw
}

func (r *rawRecords) entity(kw *keyword) *rawEntity {
	if kw.entity == nil {
		kw.entity = &rawEntity{name: kw.name}
		r.entities = append(r.entities, kw.entity)
	}
	return kw.entity
}

func (r *rawRecords) definedType(kw *keyword) *rawDefinedType {
	if kw.definedType == nil {
		kw.definedType = &rawDefinedType{name: kw.name}
	}
	return kw.definedType
}

func (r *rawRecords) enum(name []byte) *rawEnum {
	if e, found := r.enums[string(name)]; found {
		return e
	}
	e := &rawEnum{name: string(name)}
	r.enums[e.name] = e
	return e
}

// smallIntegers holds small sst.Integer values ready as attribute values, which saves allocating each.
var smallIntegers = func() (values [1024]interface{}) {
	for i := range values {
		values[i] = sst.IntegerOf(int64(i))
	}
	return values
}()

func integerValueOf(n int64) interface{} {
	if n >= 0 && n < int64(len(smallIntegers)) {
		return smallIntegers[n]
	}
	return sst.IntegerOf(n)
}

func (r *rawRecords) store(values []interface{}) []interface{} {
	n := len(values)
	if n > len(r.values) {
		if n > 1024 {
			return slices.Clone(values)
		}
		r.values = make([]interface{}, 64<<10)
	}
	stored := r.values[:n:n]
	r.values = r.values[n:]
	copy(stored, values)
	return stored
}

func (r *rawRecords) newList(values []interface{}) *rawList {
	if len(r.lists) == 0 {
		r.lists = make([]rawList, 4<<10)
	}
	list := &r.lists[0]
	r.lists = r.lists[1:]
	list.members = r.store(values)
	return list
}

// defineSimple records a simple entity instance of entity at record idx. It reports false, recording
// nothing, for an instance defined as entity before.
func (r *rawRecords) defineSimple(idx int32, entity *rawEntity) bool {
	rec := &r.list[idx]
	if rec.entity == entity || slices.Contains(rec.extraEntities(), entity) {
		return false
	}
	if rec.entity == nil {
		rec.entity = entity
	} else {
		rec.rare().extra = append(rec.extraEntities(), entity)
	}
	rec.name, rec.named = entity.name, entity
	return true
}

// defineMember records a member of entity for the complex instance at record idx and returns the member's record.
func (r *rawRecords) defineMember(idx int32, entity *rawEntity) int32 {
	member := int32(len(r.list))
	node := r.graph.CreateIRINode("")
	r.list = append(r.list, rawRecord{
		node: node, rawInstance: rawInstance{name: entity.name}, entity: entity, named: entity, member: true,
	})
	rec := &r.list[idx]
	rec.rare().members = append(rec.memberNodes(), node)
	rec.name, rec.named = entity.name, entity
	return member
}

// buildIndex indexes the records by their node; those of instances only referenced apart.
func (r *rawRecords) buildIndex() {
	r.index = make(map[sst.IBNode]int32, len(r.list))
	for i := range r.list {
		if r.list[i].name != "" {
			r.index[r.list[i].node] = int32(i)
		} else {
			if r.unnamed == nil {
				r.unnamed = make(map[sst.IBNode]int32)
			}
			r.unnamed[r.list[i].node] = int32(i)
		}
	}
}

func (r *rawRecords) record(node sst.IBNode) *rawRecord {
	if idx, found := r.index[node]; found {
		return &r.list[idx]
	}
	return nil
}

// referencing returns the records whose values reference node, and false when the parser's list of
// references cannot answer.
func (r *rawRecords) referencing(node sst.IBNode) ([]sst.IBNode, bool) {
	if !r.referencesTracked || r.referencesStale {
		return nil, false
	}
	if r.referrerStart == nil {
		r.referrerStart = make([]int32, len(r.list)+1)
		for _, ref := range r.references {
			r.referrerStart[ref.target+1]++
		}
		for i := 1; i < len(r.referrerStart); i++ {
			r.referrerStart[i] += r.referrerStart[i-1]
		}
		next := slices.Clone(r.referrerStart[:len(r.list)])
		r.referrers = make([]sst.IBNode, len(r.references))
		for _, ref := range r.references {
			r.referrers[next[ref.target]] = r.list[ref.owner].node
			next[ref.target]++
		}
		r.references = nil
	}
	idx, found := r.index[node]
	if !found {
		if idx, found = r.unnamed[node]; !found {
			return nil, true
		}
	}
	start, end := r.referrerStart[idx], r.referrerStart[idx+1]
	return r.referrers[start:end:end], true
}

// get returns the name and values of node's record; both are empty without one.
func (r *rawRecords) get(node sst.IBNode) rawInstance {
	if rec := r.record(node); rec != nil {
		return rec.rawInstance
	}
	return rawInstance{}
}

// lookup returns the name and values of node's record and whether it has one.
func (r *rawRecords) lookup(node sst.IBNode) (rawInstance, bool) {
	if rec := r.record(node); rec != nil {
		return rec.rawInstance, true
	}
	return rawInstance{}, false
}

func (r *rawRecords) members(node sst.IBNode) []sst.IBNode {
	if rec := r.record(node); rec != nil {
		return rec.memberNodes()
	}
	return nil
}

func (r *rawRecords) memberEntity(node sst.IBNode) entityMapping {
	if rec := r.record(node); rec != nil && rec.member {
		return rec.entity.mapping
	}
	return entityMapping{}
}

// all yields every record with a name.
func (r *rawRecords) all() iter.Seq2[sst.IBNode, rawInstance] {
	return func(yield func(sst.IBNode, rawInstance) bool) {
		for i := range r.list {
			if rec := &r.list[i]; rec.name != "" && !yield(rec.node, rec.rawInstance) {
				return
			}
		}
	}
}

// simpleInstances yields every simple instance with each of its entities.
func (r *rawRecords) simpleInstances() iter.Seq2[sst.IBNode, *rawEntity] {
	return func(yield func(sst.IBNode, *rawEntity) bool) {
		for i := range r.list {
			rec := &r.list[i]
			if rec.member || rec.entity == nil {
				continue
			}
			if !yield(rec.node, rec.entity) {
				return
			}
			for _, entity := range rec.extraEntities() {
				if !yield(rec.node, entity) {
					return
				}
			}
		}
	}
}

// complexInstances yields every complex instance with its member nodes.
func (r *rawRecords) complexInstances() iter.Seq2[sst.IBNode, []sst.IBNode] {
	return func(yield func(sst.IBNode, []sst.IBNode) bool) {
		for i := range r.list {
			if rec := &r.list[i]; len(rec.memberNodes()) > 0 && !yield(rec.node, rec.memberNodes()) {
				return
			}
		}
	}
}

// parseInstanceNumber reads the digits of an instance name after its # or @, skipping the raw
// whitespace of a hard line wrap. It reports false where strconv would report an error.
func parseInstanceNumber(text []byte) (int64, bool) {
	var n int64
	digits := 0
	for _, c := range text {
		switch {
		case c >= '0' && c <= '9':
			if digits++; digits > 18 {
				return 0, false
			}
			n = n*10 + int64(c-'0')
		case isJoiningWhitespace(int(c)):
		default:
			return 0, false
		}
	}
	return n, digits > 0
}

// parseInteger is strconv.ParseInt for an integer token, without allocating.
func parseInteger(text []byte) (int64, error) {
	for _, c := range text {
		if isJoiningWhitespace(int(c)) {
			return strconv.ParseInt(stripEmbeddedWhitespace(text), 10, 64)
		}
	}
	return strconv.ParseInt(string(text), 10, 64)
}

// parseReal is strconv.ParseFloat for a real token, without allocating.
func parseReal(text []byte) (float64, error) {
	for _, c := range text {
		if isJoiningWhitespace(int(c)) {
			return strconv.ParseFloat(stripEmbeddedWhitespace(text), 64)
		}
	}
	return strconv.ParseFloat(string(text), 64)
}

// recordParser is the state of the generated lexer and parser while they read records.
type recordParser struct {
	*rawRecords
	instanceMode       parserInstanceMode
	keywordType        parserKeywordType
	current            int32 // record of the instance being read
	currentNumber      int64 // its instance number
	member             int32 // record of the complex-instance member being read
	entityActual       *rawEntity
	definedTypeNesting int

	// Set by the lexer for the token just read.
	keywordValue   *keyword
	enumValue      *rawEnum
	stringValue    string
	realValue      float64
	integerValue   int64
	instanceValue  int32
	instanceNumber int64

	values []interface{} // values of the open record and of its open lists
	starts []int         // where each open list starts in values
}

func newRecordParser(records *rawRecords) *recordParser {
	records.referencesTracked = true
	return &recordParser{rawRecords: records}
}

func (p *recordParser) owner() int32 {
	if p.instanceMode == parserComplexEntityInstance {
		return p.member
	}
	return p.current
}

// addReference adds a reference to the record target as a value.
func (p *recordParser) addReference(target int32) {
	p.add(p.list[target].node)
	owner := p.owner()
	if rec := &p.list[target]; rec.lastReferrer != owner+1 {
		rec.lastReferrer = owner + 1
		p.references = append(p.references, rawReference{target: target, owner: owner})
	}
}

func (p *recordParser) add(value interface{}) {
	p.values = append(p.values, value)
}

func (p *recordParser) startRecord() {
	p.values, p.starts = p.values[:0], p.starts[:0]
}

func (p *recordParser) pushList() {
	p.starts = append(p.starts, len(p.values))
}

// popList closes the innermost open list and returns its value.
func (p *recordParser) popList() interface{} {
	start := p.starts[len(p.starts)-1]
	p.starts = p.starts[:len(p.starts)-1]
	members := p.values[start:]
	p.values = p.values[:start]
	if len(members) == 0 {
		return p.emptyAggregate
	}
	return p.newList(members)
}

// mergeList closes the innermost open list, leaving its members in the enclosing one.
func (p *recordParser) mergeList() {
	p.starts = p.starts[:len(p.starts)-1]
}

// endRecord gives the collected values to the record being read.
func (p *recordParser) endRecord() {
	if len(p.values) == 0 {
		return
	}
	rec := &p.list[p.owner()]
	if rec.MixedValues != nil {
		p.referencesStale = true
	}
	rec.MixedValues = p.store(p.values)
}

// keywordRead takes the keyword just read as the entity of a record or as a typed parameter's defined type.
func (p *recordParser) keywordRead() {
	if p.instanceMode == parserNoInstanceMode {
		return
	}
	switch p.keywordType {
	case parserEntity:
		p.entityActual = p.entity(p.keywordValue)
	case parserDefinedType:
		p.add(p.definedType(p.keywordValue))
	}
}
