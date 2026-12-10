// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
const browserScript = html.slice(html.indexOf('    function renderReferences('), html.indexOf("    el('previous').onclick"));
const inspectionScript = fs.readFileSync(path.join(__dirname, '../web/inspection.js'), 'utf8');
const ttlScript = fs.readFileSync(path.join(__dirname, '../web/ttl.js'), 'utf8');
const branchDiffScript = fs.readFileSync(path.join(__dirname, '../web/branchdiff.js'), 'utf8');

function harness() {
  const elements = new Map();
  const calls = [];
  const exports = [];
  const errors = [];
  const timers = new Map();
  const selections = [];
  let timerId = 0;
  const state = {path:[{raw:'Yw',display:'c'}], page:0, pageCursors:[''], mode:'remote', inspectionSource:'server:443#parts', transactionId:'7'};
  const element = id => {
    if (!elements.has(id)) elements.set(id, {
      innerHTML:'', textContent:'', value:'', disabled:false, hidden:false, style:{},
      querySelector:selector => element(selector),
      buttons:[], hashButtons:[], querySelectorAll(selector) { return selector === '.find-entry-references' ? this.hashButtons : this.buttons; }
    });
    return elements.get(id);
  };
  const context = vm.createContext({
    state, AbortController, URLSearchParams, TextDecoder, TextEncoder, Uint8Array, atob, Blob,
    el:element,
    document:{querySelectorAll:() => [], querySelector:() => element('card'), createRange:() => ({selectNodeContents:node => selections.push(node)})},
    window:{getSelection:() => ({removeAllRanges(){},addRange(){}})},
    escapeHTML:value => String(value ?? ''), formatBytes:value => `${value} bytes`,
    setTimeout:(callback, delay) => { timers.set(++timerId, {callback,delay}); return timerId; }, clearTimeout:id => timers.delete(id),
    showError:error => { if (error) errors.push(error.message); },
    loadDatasets() {}
  });
  const run = code => vm.runInContext(code, context);
  run(browserScript);
  run(inspectionScript);
  run(ttlScript);
  run(branchDiffScript);
  context.captureExport = (name, data) => exports.push({name, data:JSON.parse(JSON.stringify(data))});
  run('downloadInspectionJSON = captureExport');
  const respond = callback => {
    context.fetch = async (url, options = {}) => {
      calls.push({url, options});
      return callback(url, options);
    };
    context.getJSON = async (url, options) => {
      const response = await context.fetch(url, options);
      const data = await response.json();
      if (!response.ok) throw new Error(data.error);
      return data;
    };
  };
  respond(() => ({ok:true,json:async () => ({entries:[],transactionId:'8'})}));
  return {element, run, respond, state, calls, exports, errors, timers, selections, context};
}

const event = '{preventDefault(){}}';
const response = data => ({ok:true,json:async () => data});
const turtleResponse = events => ({ok:true,text:async () => events.map(item => JSON.stringify(item)).join('\n')+'\n'});

test('UUID selection shows the accepted format and current Bucket guidance', () => {
  const h = harness();
  h.element('inspectionKeyFormat').value = 'uuid';
  h.element('inspectionKeyFormat').onchange();
  assert.match(h.element('inspectionKey').placeholder, /^[0-9a-f]{8}-/);
  assert.match(h.element('inspectionKeyHint').textContent, /urn:uuid/);
  assert.match(h.element('inspectionKeyHint').textContent, /open ds first/);
  h.element('inspectionKeyFormat').value = 'hash';
  h.element('inspectionKeyFormat').onchange();
  assert.match(h.element('inspectionKeyHint').textContent, /current Bucket/);
});

test('each key format shows its own example and byte encoding guidance', () => {
  const h = harness();
  for (const [format, example, guidance] of [
    ['hash', '5KNPaqqo', /44-character.*32-byte/],
    ['hex', '00ff10', /even number.*without spaces/],
    ['base64', 'AP8Q', /standard Base64.*padding/],
    ['text', 'message', /Case and spaces are preserved/]
  ]) {
    h.element('inspectionKeyFormat').value = format;
    h.element('inspectionKeyFormat').onchange();
    assert.ok(h.element('inspectionKey').placeholder.startsWith(example));
    assert.match(h.element('inspectionKeyHint').textContent, guidance);
    assert.match(h.element('inspectionKeyHint').textContent, /only the current Bucket/);
  }
});

test('record reference action uses the complete Hash and the metadata scope', async () => {
  const h = harness();
  const button = {};
  h.element('entries').hashButtons = [button];
  h.run("renderRows([{kind:'bucket',raw:'key',key:'6T4QiRyk',fullHash:'6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu'}])");
  assert.match(h.element('entries').innerHTML, /6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu/);
  assert.match(h.element('entries').innerHTML, /title="Find records that reference this Hash"/);
  assert.match(h.element('entries').innerHTML, /aria-label="Find references to this Hash"/);
  assert.match(h.element('entries').innerHTML, /<svg/);
  assert.doesNotMatch(h.element('entries').innerHTML, />Find references<\/button>/);
  h.respond(() => response({matches:[],scannedEntries:1,transactionId:'7'}));
  button.onclick({stopPropagation(){}});
  await new Promise(resolve => setImmediate(resolve));
  const query = new URL(h.calls[0].url, 'http://localhost').searchParams;
  assert.equal(query.get('hash'), '6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu');
  assert.equal(query.get('path'), null);
  assert.equal(h.element('inspectionHashScope').value, 'metadata');
});

test('object list columns use summaries and nested records restore raw columns', () => {
  const h = harness();
  h.run("renderRows([{kind:'bucket',raw:'key',key:'commit',summary:{message:'Update equipment',author:'alice@example.com',timestamp:'2026-11-11T09:30:00Z'}}])");
  assert.match(h.element('entryHeaders').innerHTML, /Commit Hash.*Message.*Author.*Time.*Actions/);
  assert.match(h.element('entries').innerHTML, /Update equipment/);
  assert.match(h.element('entries').innerHTML, /alice@example.com/);
  assert.doesNotMatch(h.element('entries').innerHTML, /<br>/);
  h.state.path = [{raw:'ZHM',display:'ds'}];
  h.run("renderRows([{kind:'bucket',key:'uuid',summary:{dataset_iri:'urn:example:equipment',branches:['master','feature']}}])");
  assert.match(h.element('entryHeaders').innerHTML, /Dataset UUID.*Dataset IRI.*Branches/);
  assert.match(h.element('entries').innerHTML, /master, feature/);
  h.state.path = [{raw:'bmdy',display:'ngr'}];
  h.run("renderRows([{kind:'value',key:'revision',namedGraphIRI:'urn:example:equipment',valueSize:1024}])");
  assert.match(h.element('entryHeaders').innerHTML, /NamedGraph IRI/);
  assert.match(h.element('entries').innerHTML, /urn:example:equipment/);
  h.state.path = [{raw:'ZHNy',display:'dsr'}];
  h.run("renderRows([{kind:'bucket',key:'revision',summary:{defaultRevision:'hash',direct_import_count:2,named_graph_index_count:7,counts_complete:false,truncated:true}}])");
  assert.match(h.element('entries').innerHTML, /≥ 2/);
  assert.match(h.element('bucketSummaryNotice').title, /partial/);
  h.state.path = [{raw:'bG9n',display:'log'}];
  h.run("renderRows([{kind:'bucket',key:'99',summary:{operation:'admin',details:'message=Initial Repository'}}])");
  assert.match(h.element('entryHeaders').innerHTML, /Record.*Time.*Operation.*Details/);
  assert.match(h.element('entries').innerHTML, /Initial Repository/);
  h.state.path.push({raw:'entry',display:'99'});
  h.run("renderRows([{kind:'value',key:'type',valuePreview:'admin'}])");
  assert.match(h.element('entryHeaders').innerHTML, /Type.*Key.*SST meaning.*Value preview/);
  assert.equal(h.element('entryTable').className, '');
});

test('older servers show unavailable summaries without additional reads', async () => {
  const h = harness();
  h.respond(() => response({entries:[{kind:'bucket',key:'commit'}],transactionId:'7',summaryNotice:'Object summaries require an updated Repository server.'}));
  await h.run('openBucket(state.path)');
  assert.equal(h.calls.length, 1);
  assert.match(h.element('bucketSummaryNotice').title, /updated Repository server/);
  assert.match(h.element('entryHeaders').innerHTML, /Commit Hash/);
});

test('Dataset references show meanings and DSR identity and Hashes remain accessible', () => {
  const h = harness();
  h.state.path = [{raw:'ZHM',display:'ds'},{raw:'dataset',display:'uuid'}];
  h.state.datasetIRI = 'urn:example:equipment';
  h.run("renderRows([{raw:'branch',kind:'value',key:'0x00master',summary:{reference_type:'branch',reference_name:'master',message:'Stable update',author:'alice@example.com'}},{raw:'iri',kind:'value',summary:{reference_type:'dataset_iri'}}])");
  assert.match(h.element('entryHeaders').innerHTML, /Type.*Name.*Commit message.*Author.*Time/);
  assert.match(h.element('entries').innerHTML, /Branch.*master.*Stable update/);
  assert.doesNotMatch(h.element('entries').innerHTML, /0x00master/);
  assert.equal(h.state.visibleEntryCount, 1);
  assert.equal(h.element('datasetIRIValue').textContent, 'urn:example:equipment');
  h.state.path = [{raw:'ZHNy',display:'dsr'}];
  h.run("renderRows([{key:'hash',fullHash:'6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu',summary:{dataset_iri:'urn:example:equipment',defaultRevision:'6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu'}}])");
  assert.match(h.element('entryHeaders').innerHTML, /Dataset IRI/);
  assert.match(h.element('entries').innerHTML, /class="hash-cell"/);
  assert.match(h.element('entryHeaders').innerHTML, /width:370px/);
});

test('DSR lists omit index counts and render the entire Dataset IRI without ellipsis', () => {
  const h = harness();
  h.state.path = [{raw:'ZHNy',display:'dsr'}];
  h.context.longIRI = 'https://example.com/' + 'dataset/'.repeat(200);
  h.run("renderRows([{raw:'revision',kind:'bucket',summary:{dataset_iri:longIRI,named_graph_index_count:99999,counts_complete:true}}])");
  assert.doesNotMatch(h.element('entryHeaders').innerHTML, /Index entries/);
  assert.doesNotMatch(h.element('entries').innerHTML, /99999/);
  assert.match(h.element('entries').innerHTML, /class="summary-cell dataset-iri"/);
  assert.ok(h.element('entries').innerHTML.includes(h.context.longIRI));
  assert.match(html, /#entryTable \.dataset-iri\s*\{[^}]*white-space: normal;[^}]*overflow: visible;[^}]*text-overflow: clip;/);
});

test('Commit details show semantic fields and trailing reference icons with value-only copying', () => {
  const h = harness();
  h.state.path = [{raw:'Yw',display:'c'},{raw:'commit',display:'Commit Hash'}];
  const reference = {label:'DatasetRevision complete Hash',title:'DatasetRevision',value:'complete Hash',path:[{raw:'ZHNy',display:'dsr'},{raw:'revision',display:'Revision Hash'}]};
  h.context.commitEntries = [
    {raw:'message',key:'raw-message-key',kind:'value',valuePreview:'raw-message-value',meaning:'Commit message',summary:{message:'Semantic update\nSecond line'}},
    {raw:'author',key:'raw-author-key',kind:'value',valuePreview:'raw-author-value',meaning:'Commit author',summary:{author:'alice@example.com',timestamp:'2026-11-16T01:00:00Z'}},
    {raw:'dataset',key:'raw-dataset-key',kind:'value',meaning:'Dataset revision',references:[reference]}
  ];
  h.run('renderRows(commitEntries)');
  assert.match(h.element('entryHeaders').innerHTML, /SST meaning.*Details.*Actions/);
  assert.doesNotMatch(h.element('entryHeaders').innerHTML, /Key|Value preview|Bytes/);
  assert.doesNotMatch(h.element('entries').innerHTML, /raw-message-key|raw-message-value|raw-author-key|raw-author-value|raw-dataset-key/);
  assert.match(h.element('entries').innerHTML, /Semantic update\nSecond line/);
  assert.match(h.element('entries').innerHTML, /Commit author/);
  assert.match(h.element('entries').innerHTML, /data-copy-value>alice@example.com<\/span>/);
  assert.match(h.element('entries').innerHTML, /class="reference reference-icon"/);
  const navigation = [];
  h.context.openBucket = path => navigation.push(path);
  const button = {dataset:{ref:encodeURIComponent(JSON.stringify(reference))}};
  const target = {closest:selector => selector === 'button.reference' || selector === 'button,a' ? button : null};
  h.element('entries').onclick({target,detail:1});
  [...h.timers.values()].find(timer => timer.delay === 250).callback();
  assert.equal(JSON.stringify(navigation[0]), JSON.stringify(reference.path));
  const author = {textContent:'alice@example.com'};
  h.element('entries').ondblclick({target:{closest:selector => selector === '[data-copy-value]' ? author : null},preventDefault(){}});
  assert.equal(h.selections.at(-1), author);
});

test('single click waits to navigate and double click cancels navigation and selects the cell', () => {
  const h = harness();
  const navigation = [];
  h.context.openBucket = path => navigation.push(path);
  h.run("renderRows([{raw:'commit',kind:'bucket',key:'Commit Hash'}])");
  const value = {textContent:'the complete value'};
  const cell = {querySelector:() => value};
  const row = {dataset:{key:'commit'}};
  const target = {closest:selector => selector === 'tr[data-key]' ? row : selector === 'td' ? cell : null};
  h.element('entries').onclick({target,detail:1});
  assert.equal(navigation.length, 0);
  assert.ok([...h.timers.values()].some(timer => timer.delay === 250));
  h.element('entries').onclick({target,detail:2});
  h.element('entries').ondblclick({target,preventDefault(){}});
  assert.equal([...h.timers.values()].filter(timer => timer.delay === 250).length, 0);
  assert.equal(h.selections[0], value);
  h.element('entries').onclick({target,detail:1});
  [...h.timers.values()].find(timer => timer.delay === 250).callback();
  assert.equal(navigation.length, 1);
  assert.equal(navigation[0][1].raw, 'commit');
});

test('DatasetRevision details hide raw columns and keep imported targets behind trailing icons', () => {
  const h = harness();
  const navigation = [];
  h.context.openBucket = (...args) => navigation.push(args);
  h.state.path = [{raw:'ZHNy',display:'dsr'},{raw:'revision',display:'revision Hash'}];
  const references = [
    {label:'Imported Dataset 12345678-1234-5678-9abc-123456789abc',title:'Imported Dataset',value:'12345678-1234-5678-9abc-123456789abc',path:[{raw:'ZHM',display:'ds'}],focus:'dataset'},
    {label:'Imported DatasetRevision 6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu',title:'Imported DatasetRevision',value:'6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu',path:[{raw:'ZHNy',display:'dsr'},{raw:'import',display:'import Hash'}]}
  ];
  h.context.sampleEntries = [{raw:'import-key',key:'raw-key-hidden',kind:'value',valuePreview:'raw-value-hidden',meaning:'Directly imported Dataset',identifier:references[0].value,interpretation:'Directly imported Dataset 12345678-1234-5678-9abc-123456789abc',references}];
  h.run('renderRows(sampleEntries)');
  assert.equal(h.element('entryTable').className, 'object-list dsr-details');
  assert.match(h.element('entryHeaders').innerHTML, /SST meaning.*Details.*Actions/);
  assert.doesNotMatch(h.element('entryHeaders').innerHTML, /Key|Value preview|Bytes/);
  const content = h.element('entries').innerHTML;
  assert.doesNotMatch(content, /raw-key-hidden|raw-value-hidden/);
  assert.match(content, /Directly imported Dataset/);
  assert.equal((content.match(/class="reference reference-icon"/g) || []).length, 2);
  assert.match(content, /class="meaning"><span class="summary-cell">Directly imported Dataset<\/span><\/td>/);
  assert.match(content, /class="reference-value" data-copy-value>6T4QiRykfdQoiLonkAKhbrfLtw2AbUHojmbGoYmpuadu<\/span>/);
  assert.match(content, /aria-label="Open Imported DatasetRevision/);
  assert.match(content, /aria-label="Read raw value"/);
  for (const reference of references) {
    const button = {dataset:{ref:encodeURIComponent(JSON.stringify(reference))}};
    const target = {closest:selector => selector === 'button.reference' ? button : selector === 'button,a' ? button : null};
    h.element('entries').onclick({target,detail:1});
    [...h.timers.values()].find(timer => timer.delay === 250).callback();
    const args = navigation.at(-1);
    assert.equal(JSON.stringify(args[0]), JSON.stringify(reference.path));
    assert.equal(args[2], reference.focus || '');
  }
  const value = {textContent:references[1].value};
  const target = {closest:selector => selector === '[data-copy-value]' ? value : null};
  h.element('entries').ondblclick({target,preventDefault(){}});
  assert.equal(h.selections.at(-1), value);
  h.element('bucketIdentity').ondblclick({target,preventDefault(){}});
  assert.equal(h.selections.at(-1), value);
});

test('older servers resolve missing DSR identity in the background and cache it per transaction', async () => {
  const h = harness();
  h.state.path = [{raw:'ZHNy',display:'dsr'}];
  h.state.bucketReadID = 1;
  h.context.identityEntries = [{raw:'revision',kind:'bucket',summary:{default_named_graph_revision:'AP8='}}];
  h.respond(() => response({entries:[{namedGraphIRI:'urn:example:equipment'}],transactionId:'7'}));
  await h.run("resolveRevisionIdentities(identityEntries, state.path, '7', state.inspectionSource, 1)");
  assert.equal(h.calls.length, 1);
  const query = new URL(h.calls[0].url, 'http://localhost').searchParams;
  assert.equal(query.get('path'), 'bmdy');
  assert.equal(query.get('focus'), 'AP8');
  assert.equal(query.get('tx'), '7');
  assert.equal(h.element('[data-revision="revision"]').textContent, 'urn:example:equipment');
  h.context.identityEntries[0].resolvedDatasetIRI = '';
  await h.run("resolveRevisionIdentities(identityEntries, state.path, '7', state.inspectionSource, 1)");
  assert.equal(h.calls.length, 1);
  h.context.identityEntries[0].resolvedDatasetIRI = '';
  await h.run("resolveRevisionIdentities(identityEntries, state.path, '8', state.inspectionSource, 1)");
  assert.equal(h.calls.length, 2);
  assert.equal(h.element('[data-revision="revision"]').textContent, 'Unavailable');
});

test('DSR detail fallback reads the default graph when not on the current page and rejects stale results', async () => {
  const h = harness();
  h.state.path = [{raw:'ZHNy',display:'dsr'},{raw:'revision',display:'revision Hash'}];
  h.state.bucketReadID = 1;
  h.respond(url => response(new URL(url, 'http://localhost').searchParams.get('path') === 'ZHNy'
    ? {entries:[{raw:'AA',rawValue:'AP8='}],transactionId:'7'}
    : {entries:[{namedGraphIRI:'urn:example:equipment'}],transactionId:'7'}));
  await h.run("resolveRevisionIdentities([], state.path, '7', state.inspectionSource, 1)");
  assert.equal(h.calls.length, 2);
  assert.equal(h.state.datasetIRI, 'urn:example:equipment');
  assert.equal(h.element('datasetIRIValue').textContent, 'urn:example:equipment');
  h.state.datasetIRI = '';
  let finish;
  h.respond(() => new Promise(resolve => { finish = resolve; }));
  const pending = h.run("resolveRevisionIdentities([], state.path, '8', state.inspectionSource, 1)");
  h.run('resetInspection()');
  assert.equal(h.calls.at(-1).options.signal.aborted, true);
  finish(response({entries:[],datasetIRI:'urn:stale',transactionId:'8'}));
  await pending;
  assert.equal(h.state.datasetIRI, '');
});

test('old truncated DSR identity is replaced with the complete SST header IRI', async () => {
  const h = harness();
  h.state.path = [{raw:'ZHNy',display:'dsr'}];
  h.state.bucketReadID = 1;
  const iri = 'urn:example:' + 'x'.repeat(5000);
  h.context.identityEntries = [{raw:'revision',kind:'bucket',summary:{dataset_iri:iri.slice(0,1024),truncated:true,default_named_graph_revision:'AP8='}}];
  h.respond(() => response({entries:[{namedGraphIRI:iri}],transactionId:'7'}));
  await h.run("resolveRevisionIdentities(identityEntries, state.path, '7', state.inspectionSource, 1)");
  assert.equal(h.calls.length, 1);
  assert.equal(h.element('[data-revision="revision"]').textContent, iri);
  h.run('renderRows(identityEntries)');
  assert.ok(h.element('entries').innerHTML.includes(iri));
});

test('DSR identity lookups bound concurrency and reuse a shared default graph', async () => {
  const h = harness();
  h.state.path = [{raw:'ZHNy',display:'dsr'}];
  h.state.bucketReadID = 1;
  h.context.identityEntries = Array.from({length:9}, (_, index) => ({raw:`revision${index}`,kind:'bucket',summary:{default_named_graph_revision:`AA${index % 8}=`}}));
  let active = 0;
  let maximum = 0;
  h.respond(async () => {
    maximum = Math.max(maximum, ++active);
    await new Promise(resolve => setImmediate(resolve));
    active--;
    return response({entries:[{namedGraphIRI:'urn:example:equipment'}],transactionId:'7'});
  });
  await h.run("resolveRevisionIdentities(identityEntries, state.path, '7', state.inspectionSource, 1)");
  assert.equal(maximum, 4);
  assert.equal(h.calls.length, 8);
  assert.ok(h.context.identityEntries.every(entry => entry.resolvedDatasetIRI === 'urn:example:equipment'));
});

test('older Dataset details retain Branch names and load Commit fields without replacing the table', async () => {
  const h = harness();
  h.state.path = [{raw:'ZHM',display:'ds'}];
  h.state.bucketReadID = 1;
  h.context.identityEntries = [{raw:'dataset',summary:{dataset_iri:'urn:example:equipment'}}];
  await h.run("resolveDatasetDetails(identityEntries, state.path, '7', state.inspectionSource, 1)");
  h.state.path.push({raw:'dataset',display:'Dataset UUID'});
  h.context.detailEntries = ['master','review'].map(name => ({raw:name,kind:'value',summary:{reference_type:'branch',reference_name:name,referenced_commit:'AP8=',referencedCommit:'commit Hash',detailsPending:true}}));
  h.run('renderRows(detailEntries)');
  const table = h.element('entries').innerHTML;
  assert.match(table, /Branch.*master/);
  h.respond(() => response({entries:[{summary:{message:'Stable update',author:'alice@example.com',timestamp:'2026-11-16T01:00:00Z'}}],transactionId:'7'}));
  await h.run("resolveDatasetDetails(detailEntries, state.path, '7', state.inspectionSource, 1)");
  assert.equal(h.calls.length, 1);
  const query = new URL(h.calls[0].url, 'http://localhost').searchParams;
  assert.equal(query.get('path'), 'Yw');
  assert.equal(query.get('focus'), 'AP8');
  assert.equal(query.get('tx'), '7');
  assert.equal(h.element('datasetIRIValue').textContent, 'urn:example:equipment');
  assert.equal(h.element('[data-dataset-record="master"][data-field="message"]').textContent, 'Stable update');
  assert.equal(h.element('[data-dataset-record="review"][data-field="author"]').textContent, 'alice@example.com');
  assert.equal(h.element('entries').innerHTML, table);
  assert.equal(h.context.detailEntries[0].summary.detailsPending, false);
});

test('Dataset compatibility reads reject transaction changes and stop updating after navigation', async () => {
  const h = harness();
  h.state.path = [{raw:'ZHM',display:'ds'},{raw:'dataset',display:'Dataset UUID'}];
  h.state.bucketReadID = 1;
  h.state.datasetIRI = 'urn:example:equipment';
  h.context.detailEntries = [{raw:'master',summary:{referenced_commit:'AP8=',referencedCommit:'commit Hash',detailsPending:true}}];
  h.respond(() => response({entries:[{summary:{message:'Wrong transaction'}}],transactionId:'8'}));
  await h.run("resolveDatasetDetails(detailEntries, state.path, '7', state.inspectionSource, 1)");
  const node = h.element('[data-dataset-record="master"][data-field="message"]');
  assert.equal(node.textContent, 'Commit details unavailable');
  assert.match(node.title, /Repository changed/);
  let finish;
  h.respond(() => new Promise(resolve => { finish = resolve; }));
  const pending = h.run("resolveDatasetDetails(detailEntries, state.path, '7', state.inspectionSource, 1)");
  h.run('resetInspection()');
  assert.equal(h.calls.at(-1).options.signal.aborted, true);
  finish(response({entries:[{summary:{message:'Stale update'}}],transactionId:'7'}));
  await pending;
  assert.notEqual(node.textContent, 'Stale update');
});

test('exact lookup binds the source and format and exports the displayed transaction', async () => {
  const h = harness();
  h.element('inspectionKey').value = 'abcd';
  h.element('inspectionKeyFormat').value = 'hex';
  await h.run(`lookupInspectionKey(${event})`);
  const query = new URL(h.calls[0].url, 'http://localhost').searchParams;
  assert.equal(query.get('source'), 'server:443#parts');
  assert.equal(query.get('focusFormat'), 'hex');
  assert.equal(query.get('focusText'), 'abcd');
  assert.equal(query.get('path'), 'Yw');
  h.state.transactionId = '99';
  h.state.inspectionSource = 'another:443';
  h.element('exportBucketPage').onclick();
  assert.equal(h.exports[0].data.transactionId, '8');
  assert.equal(h.exports[0].data.source, 'server:443#parts');
  assert.equal(h.exports[0].data.previewBytes, 4096);
  assert.equal(h.exports[0].data.valueEncoding, 'base64');
});

test('raw value actions retain the displayed transaction and bind full downloads', async () => {
  const h = harness();
  const button = {};
  h.element('entries').buttons = [button];
  h.run("renderRows([{kind:'value',raw:'aw',key:'key',valueSize:3}])");
  assert.match(h.element('entries').innerHTML, /title="View raw value"/);
  assert.match(h.element('entries').innerHTML, /aria-label="Read raw value"/);
  assert.match(h.element('entries').innerHTML, /<svg/);
  assert.doesNotMatch(h.element('entries').innerHTML, />Read value<\/button>/);
  h.state.transactionId = '99';
  h.respond(() => response({data:'AP9h',totalSize:3,nextOffset:0,transactionId:'7'}));
  button.onclick({stopPropagation(){}});
  await new Promise(resolve => setImmediate(resolve));
  const query = new URL(h.calls[0].url, 'http://localhost').searchParams;
  assert.equal(query.get('tx'), '7');
  assert.equal(h.element('inspectionValueHex').textContent, '00 ff 61');
  assert.equal(h.element('inspectionValuePanel').hidden, false);
  const download = new URL(h.element('downloadInspectionValue').href, 'http://localhost');
  assert.equal(download.searchParams.get('download'), '1');
  assert.equal(download.searchParams.get('source'), 'server:443#parts');
  assert.equal(download.searchParams.get('tx'), '7');
});

test('NGR opens Turtle on demand for local sources and keeps binary download available', async () => {
  const h = harness();
  h.state.mode = 'local';
  h.state.path = [{raw:'bmdy',display:'ngr'}];
  h.run("renderRows([{raw:'hash',kind:'value',key:'revision',valueSize:200}])");
  assert.match(h.element('entries').innerHTML, /aria-label="Preview NamedGraph"/);
  h.respond(() => turtleResponse([
    {phase:'reading',received:200,total:200}, {phase:'converting'},
    {phase:'complete',iri:'urn:example:graph',text:'<urn:example:graph> <urn:label> "<script>" .',transactionId:'7',filename:'graph.ttl'}
  ]));
  await h.run("showInspectionValue(state.path,{raw:'hash',kind:'value',key:'revision',valueSize:200})");
  assert.equal(h.calls.length,1);
  const query = new URL(h.calls[0].url,'http://localhost');
  assert.equal(query.pathname,'/api/ttl');
  assert.equal(query.searchParams.get('path'),'bmdy');
  assert.equal(query.searchParams.get('tx'),'7');
  assert.equal(h.element('inspectionValuePanel').hidden,false);
  assert.equal(h.element('inspectionTurtlePanel').hidden,false);
  assert.match(h.element('inspectionTTLText').textContent, /<script>/);
  assert.equal(h.element('inspectionTTLText').innerHTML,'');
  assert.equal(h.element('downloadInspectionTTL').disabled,false);
  assert.equal(h.element('inspectionTTLStatus').ariaBusy,'false');
  assert.match(h.element('downloadInspectionValue').href,/download=1/);
  h.respond(() => response({data:'YQ==',totalSize:200,transactionId:'7'}));
  await h.element('inspectionRawTab').onclick();
  assert.equal(h.element('inspectionValueHex').textContent,'61');
  await h.element('inspectionTurtleTab').onclick();
  assert.equal(h.calls.length,2);
});

test('Turtle fragments are explicit and full downloads save the complete response', async () => {
  const h = harness();
  h.state.path = [{raw:'bmdy',display:'ngr'}];
  h.respond(() => turtleResponse([{phase:'complete',text:'fragment',iri:'urn:graph',transactionId:'7',filename:'encoded-iri.ttl',truncated:true}]));
  await h.run("showInspectionValue(state.path,{raw:'hash',kind:'value',key:'revision'})");
  assert.match(h.element('inspectionTTLNotice').textContent,/Preview fragment/);
  const downloads=[];
  h.context.saveInspectionBlob=(name,blob) => downloads.push({name,blob});
  h.respond(() => ({ok:true,headers:{get:()=>'text/turtle; charset=utf-8'},blob:async()=>new Blob(['complete Turtle'])}));
  await h.element('downloadInspectionTTL').onclick();
  assert.equal(downloads[0].name,'encoded-iri.ttl');
  assert.equal(await downloads[0].blob.text(),'complete Turtle');
  assert.equal(new URL(h.calls.at(-1).url,'http://localhost').searchParams.get('download'),'1');
});

test('Turtle permission errors and cancelled reads never expose stale results', async () => {
  const h = harness();
  h.state.path = [{raw:'bmdy',display:'ngr'}];
  h.respond(() => turtleResponse([{phase:'error',status:403,error:'Admin required'}]));
  await h.run("showInspectionValue(state.path,{raw:'hash',kind:'value',key:'revision'})");
  assert.equal(h.element('inspectionTTLStatus').textContent,'Admin required');
  assert.equal(h.element('downloadInspectionTTL').disabled,true);
  let finish;
  h.respond(() => new Promise(resolve => {finish=resolve;}));
  const pending=h.run("showInspectionValue(state.path,{raw:'hash2',kind:'value',key:'revision2'})");
  h.run('resetInspection()');
  assert.equal(h.calls.at(-1).options.signal.aborted,true);
  finish(turtleResponse([{phase:'complete',text:'STALE',iri:'urn:old',transactionId:'7',filename:'old.ttl'}]));
  await pending;
  assert.notEqual(h.element('inspectionTTLText').textContent,'STALE');
  assert.equal(h.element('inspectionValuePanel').hidden,true);
});

test('Turtle event decoding tolerates UTF-8 chunk boundaries and rejects interrupted output', async () => {
  const h = harness();
  const data=new TextEncoder().encode(JSON.stringify({phase:'complete',text:'中文',transactionId:'7'})+'\n');
  h.context.streamResponse={ok:true,body:new ReadableStream({start(controller){for(let i=0;i<data.length;i+=3) controller.enqueue(data.slice(i,i+3));controller.close();}})};
  const events=[];
  h.context.receiveEvent=event=>events.push(event);
  await h.run('readTurtleEvents(streamResponse,receiveEvent)');
  assert.equal(events[0].text,'中文');
  h.context.streamResponse=turtleResponse([{phase:'converting'}]);
  await assert.rejects(h.run('readTurtleEvents(streamResponse,receiveEvent)'),/interrupted/);
});

test('Hash scan continuation freezes scope and transaction and stops after conflict', async () => {
  const h = harness();
  h.element('inspectionHashScope').value = 'current';
  h.element('inspectionHash').value = 'hash';
  h.respond(() => response({matches:[],scannedEntries:10000,nextCursor:'cursor',transactionId:'7'}));
  await h.run(`findInspectionHash(${event})`);
  assert.equal(h.element('continueInspectionHash').disabled, false);
  h.state.path = [{raw:'ZHM',display:'ds'}];
  h.respond(() => ({ok:false,status:409,json:async () => ({error:'Repository changed'})}));
  await h.run('continueInspectionHash()');
  const query = new URL(h.calls[1].url, 'http://localhost').searchParams;
  assert.equal(query.get('path'), 'Yw');
  assert.equal(query.get('cursor'), 'cursor');
  assert.equal(query.get('tx'), '7');
  assert.equal(h.element('continueInspectionHash').disabled, true);
  h.element('exportInspectionHash').onclick();
  assert.equal(h.exports[0].data.complete, false);
  assert.equal(h.exports[0].data.stale, true);
  assert.equal(h.exports[0].data.scannedEntries, 10000);
  await h.run('continueInspectionHash()');
  assert.equal(h.calls.length, 2);
});

test('reset aborts a pending scan and restores controls without stale results', async () => {
  const h = harness();
  h.element('inspectionHashScope').value = 'metadata';
  h.element('inspectionHash').value = 'hash';
  let finish;
  h.respond(() => new Promise(resolve => { finish = resolve; }));
  const pending = h.run(`findInspectionHash(${event})`);
  assert.equal(h.element('findInspectionHash').disabled, true);
  h.run('resetInspection()');
  assert.equal(h.calls[0].options.signal.aborted, true);
  assert.equal(h.element('findInspectionHash').disabled, false);
  finish(response({matches:[],scannedEntries:1,transactionId:'7'}));
  await pending;
  assert.equal(h.element('inspectionHashStatus').textContent, '');
  assert.equal(h.element('exportInspectionHash').disabled, true);
});

test('new navigation supersedes earlier responses and focused reads clear pagination', async () => {
  const h = harness();
  let finish;
  h.respond(() => new Promise(resolve => { finish = resolve; }));
  const first = h.run("openBucket([{raw:'Yw',display:'c'}])");
  assert.match(h.element('bucketStatus').textContent, /Loading c/);
  assert.equal(h.element('bucketInspector').ariaBusy, 'true');
  h.respond(() => response({entries:[],transactionId:'9'}));
  await h.run("openBucket([{raw:'ZHM',display:'ds'}])");
  assert.equal(h.calls[0].options.signal.aborted, true);
  assert.equal(h.element('bucketInspector').ariaBusy, 'false');
  finish(response({entries:[],transactionId:'8'}));
  await first;
  assert.equal(h.state.transactionId, '9');
  assert.equal(h.state.path[0].display, 'ds');
  h.state.pageCursors = ['', 'old-cursor'];
  await h.run("openBucket(state.path, 1, 'key', '9')");
  const query = new URL(h.calls.at(-1).url, 'http://localhost').searchParams;
  assert.equal(query.get('after'), null);
  assert.equal(query.get('focus'), 'key');
  assert.equal(h.state.page, 0);
});

test('source reset suppresses an old value response and errors are displayed', async () => {
  const h = harness();
  let finish;
  h.respond(() => new Promise(resolve => { finish = resolve; }));
  const pending = h.run("showInspectionValue(state.path, {raw:'aw',key:'key'})");
  h.run('resetInspection()');
  h.state.inspectionSource = 'another:443';
  finish(response({data:'YQ==',totalSize:1,transactionId:'7'}));
  await pending;
  assert.equal(h.element('inspectionValuePanel').hidden, true);
  h.respond(() => ({ok:false,status:403,json:async () => ({error:'Admin required'})}));
  await h.run("showInspectionValue(state.path, {raw:'aw',key:'key'})");
  assert.match(h.element('inspectionError').innerHTML, /Admin required/);
});

function branchDiffHarness() {
  const h = harness();
  h.state.path = [{raw:'ZHM',display:'ds'},{raw:'YAAAAAAAQACAAAAAAAABJA',display:'Dataset'}];
  h.state.datasetIRI = 'urn:example:dataset';
  const graph = {id:'60000000-0000-4000-8000-000000000124',iri:'urn:example:dataset<script>',role:'Default',from:'hashA',to:'hashB',status:'changed',imports:[{iri:'urn:example:import',from:'dsrA',to:'dsrB',status:'changed'}]};
  const overview = {transactionId:'7',datasetIRI:'urn:example:dataset',from:{branch:'master',commit:'commitA',revision:'dsrA'},to:{branch:'development',commit:'commitB',revision:'dsrB'},graphs:[graph,{...graph,id:'other',iri:'urn:unchanged',status:'unchanged',from:'same',to:'same',imports:[]}]};
  const respond = callback => h.respond(url => {
    const query = new URL(url,'http://localhost').searchParams;
    if (query.get('action') === 'branches') return response({transactionId:'7',branches:[{branch:'master'},{branch:'development'}]});
    return callback(query);
  });
  return {h,graph,overview,respond};
}

test('Branch comparison resolves the selected Dataset then lazily requests pinned graph changes',async () => {
  const {h,graph,overview,respond} = branchDiffHarness();
  h.run('syncBranchDiff()');
  assert.equal(h.element('branchDiffEntry').hidden,false);
  respond(query => {
    if (query.get('action') === 'overview') return response(overview);
    assert.equal(query.get('fromCommit'),'commitA');
    assert.equal(query.get('toCommit'),'commitB');
    assert.equal(query.get('graph'),graph.id);
    return response({transactionId:'7',rows:[{flag:1,subject:'subject',predicate:'predicate',object:'new literal'}],added:1,removed:0,total:1,nextOffset:0});
  });
  await h.element('openBranchDiff').onclick();
  assert.equal(h.element('runBranchDiff').disabled,false);
  await h.run('compareDatasetBranches()');
  assert.equal(h.calls.length,2,'overview must not request full graph Diff');
  assert.doesNotMatch(h.element('branchDiffGraphs').innerHTML,/urn:unchanged/);
  assert.match(h.element('branchDiffImports').innerHTML || '',/^$/);
  await h.run(`openBranchDiffGraph('${graph.id}')`);
  assert.equal(h.calls.length,3);
  assert.match(h.element('branchDiffImports').innerHTML,/dsrA/);
  assert.match(h.element('branchDiffTriples').innerHTML,/new literal/);
  assert.match(h.element('exportBranchDiffDetail').href,/download=1/);
  assert.equal(h.element('branchDiffGraphTitle').textContent,graph.iri);
  assert.equal(h.element('branchDiffStatus').ariaBusy,'false');
  h.element('branchDiffUnchanged').checked = true;
  h.element('branchDiffUnchanged').onchange();
  assert.match(h.element('branchDiffGraphs').innerHTML,/urn:unchanged/);
});

test('added and unchanged NamedGraphs open without computing Triple Diff',async () => {
  const {h,graph,overview,respond} = branchDiffHarness();
  graph.from = '';
  graph.status = 'added';
  respond(() => response(overview));
  await h.element('openBranchDiff').onclick();
  await h.run('compareDatasetBranches()');
  await h.run(`openBranchDiffGraph('${graph.id}')`);
  assert.equal(h.calls.length,2);
  assert.match(h.element('branchDiffTripleStatus').textContent,/added/);
  assert.equal(h.element('branchDiffPreviewA').disabled,true);
  await h.run("openBranchDiffGraph('other')");
  assert.equal(h.calls.length,2);
  assert.match(h.element('branchDiffTripleStatus').textContent,/identical/);
});

test('Branch Diff pagination keeps direction and snapshot and reset suppresses stale results',async () => {
  const {h,graph,overview,respond} = branchDiffHarness();
  respond(query => query.get('action') === 'overview' ? response(overview) : response({transactionId:'7',rows:[{flag:1,subject:'s',predicate:'p',object:'o'}],total:201,added:201,removed:0,nextOffset:200}));
  await h.element('openBranchDiff').onclick();
  await h.run('compareDatasetBranches()');
  await h.run(`openBranchDiffGraph('${graph.id}')`);
  let finish;
  h.respond(() => new Promise(resolve => {finish=resolve;}));
  const pending = h.element('branchDiffNext').onclick();
  const query = new URL(h.calls.at(-1).url,'http://localhost').searchParams;
  assert.equal(query.get('offset'),'200');
  assert.equal(query.get('tx'),'7');
  assert.equal(query.get('fromCommit'),'commitA');
  h.run('resetInspection()');
  assert.equal(h.calls.at(-1).options.signal.aborted,true);
  finish(response({transactionId:'7',rows:[{flag:1,subject:'STALE',predicate:'p',object:'o'}],total:201,nextOffset:0}));
  await pending;
  assert.equal(h.element('branchDiffPanel').hidden,true);
  assert.doesNotMatch(h.element('branchDiffTriples').innerHTML,/STALE/);
});

test('Branch Diff refuses changed transactions and displays permission errors',async () => {
  const {h,overview,respond} = branchDiffHarness();
  respond(() => response({...overview,transactionId:'8'}));
  await h.element('openBranchDiff').onclick();
  await h.run('compareDatasetBranches()');
  assert.match(h.element('branchDiffError').textContent,/Repository changed/);
  assert.equal(h.element('branchDiffOverview').hidden,true);
  h.respond(() => ({ok:false,status:403,json:async()=>({error:'Admin required'})}));
  await h.run('compareDatasetBranches()');
  assert.equal(h.element('branchDiffError').textContent,'Admin required');
  assert.equal(h.element('branchDiffOverview').hidden,true);
});

test('grouped Triple changes pair single values and keep multi-value changes separate',() => {
  const h = harness();
  const row = (subject,predicate,object,flag,extra={}) => ({subject,predicate,object,flag,...extra});
  const data = {rows:[
    row(':part',':label','"old"',-1,{pairable:true}),row(':part',':label','"new"',1,{pairable:true}),
    row(':part',':tags','"removed"',-1),row(':part',':tags','"added"',1),
    row(':new',':label','"sensor"',1,{subjectStatus:'added'}),row(':new',':quantity','2',1,{subjectStatus:'added'}),
    row(':old',':label','"legacy"',-1,{subjectStatus:'removed'})
  ]};
  h.run(`renderBranchDiffTriples(${JSON.stringify(data)})`);
  const html = h.element('branchDiffTriples').innerHTML;
  assert.equal((html.match(/class="diff-subject-header"/g)||[]).length,3);
  assert.equal((html.match(/class="diff-values paired"/g)||[]).length,1);
  assert.equal((html.match(/class="diff-arrow"/g)||[]).length,1);
  assert.equal((html.match(/diff-subject-status added/g)||[]).length,1);
  assert.equal((html.match(/diff-subject-status removed/g)||[]).length,1);
  assert.equal((html.match(/class="diff-marker"/g)||[]).length,2,'only unpaired changes need individual signs');
  assert.ok(html.indexOf('"old"') < html.indexOf('"new"'));
  assert.doesNotMatch(html,/<table|<td|<tr/);
});

test('filtered or page-split property changes do not invent pairs or whole-Subject status',() => {
  const h = harness();
  h.run(`renderBranchDiffTriples(${JSON.stringify({rows:[{subject:':existing',predicate:':label',object:'"old"',flag:-1,pairable:true}],continuedBefore:true,continuedAfter:true})})`);
  const html = h.element('branchDiffTriples').innerHTML;
  assert.doesNotMatch(html,/diff-values paired|diff-arrow|diff-subject-status/);
  assert.match(html,/diff-marker/);
  assert.match(html,/Continued from previous page/);
  assert.match(html,/continues on the next page/);
});

test('grouped values escape RDF text and double-click selects only the value',() => {
  const h = harness();
  h.context.escapeHTML = value => String(value??'').replace(/[&<>"']/g,char=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[char]));
  h.run(`renderBranchDiffTriples(${JSON.stringify({rows:[{subject:':<subject>',predicate:'<urn:predicate>',object:'"<script> & 中文"',flag:1}]})})`);
  const html = h.element('branchDiffTriples').innerHTML;
  assert.doesNotMatch(html,/<script>|:<subject>/);
  assert.match(html,/&lt;script&gt; &amp; 中文/);
  assert.match(html,/<code data-copy-value>/);
  const value = {textContent:'"<script> & 中文"'};
  let prevented = false;
  h.element('branchDiffPanel').ondblclick({target:{closest:selector=>selector==='[data-copy-value]'?value:null},preventDefault(){prevented=true;}});
  assert.equal(prevented,true);
  assert.equal(h.selections.at(-1),value);
});
