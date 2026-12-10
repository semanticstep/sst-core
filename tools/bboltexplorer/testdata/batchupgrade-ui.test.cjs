// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const script = fs.readFileSync(path.join(__dirname, '../web/batchupgrade.js'), 'utf8');

function harness() {
  const elements = new Map();
  const calls = [];
  const timers = new Map();
  let timerID = 0;
  const inputs = [{value: 'production', checked: true}, {value: 'staging', checked: false}];
  const element = id => {
    if (!elements.has(id)) elements.set(id, {
      innerHTML: '', textContent: '', disabled: false, hidden: false,
      value: '', checked: false, indeterminate: false,
      querySelectorAll: selector => id !== 'batchProfiles' ? [] : selector === 'input:checked' ? inputs.filter(input => input.checked) : inputs
    });
    return elements.get(id);
  };
  element('batchLimit').value = '512';
  element('batchDrain').value = '30';
  const context = vm.createContext({
    console, AbortController, Set, Blob, URL,
    el: element,
    state: {},
    escapeHTML: value => String(value ?? '').replace(/[&<>'"]/g, char => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', "'": '&#39;', '"': '&quot;'}[char])),
    formatBytes: value => `${value} bytes`,
    upgradePhases: {queued: 'Queued', completed: 'Completed'},
    setTimeout: callback => { timers.set(++timerID, callback); return timerID; },
    clearTimeout: id => timers.delete(id),
    window: {scrollTo() {}},
    showError: error => calls.push(['showError', error.message]),
    showRepositoryChooser: async () => calls.push(['chooser']),
    loadOverview: async () => calls.push(['overview']),
    getJSON: async url => { calls.push(['get', url]); return {connected: false}; },
    fetch: async (url, options) => {
      calls.push([url, JSON.parse(options.body)]);
      return {ok: true, json: async () => ({id: 'batch-1', state: 'planned', targets: [{profile: 'production', entry: 'default', state: 'ready'}]})};
    }
  });
  vm.runInContext(script, context);
  vm.runInContext('batchUpgradeView = {controller: new AbortController(), report: null, busy: false, maybeActive: false, selectionChanged: false, timer: null}', context);
  return {context, calls, timers, element, inputs, run: code => vm.runInContext(code, context)};
}

test('only checked ready targets can start; changed limits invalidate the plan', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'checked',state:'planned',targets:[{profile:'production',state:'current'},{profile:'staging',state:'blocked',error:'PermissionDenied'}]})`);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  assert.match(h.element('batchTargets').innerHTML, /PermissionDenied/);
  h.run(`renderBatchUpgrade({id:'checked',state:'planned',targets:[{profile:'production',state:'ready'}]})`);
  assert.equal(h.element('startBatchUpgrade').disabled, false);
  h.element('batchLimit').value = '1024';
  h.element('batchLimit').oninput();
  assert.equal(h.element('startBatchUpgrade').disabled, true);
});

test('current encoding is distinguished from maintenance Bucket removal', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'checked',state:'planned',targets:[{profile:'production',state:'current',plan:{strategy:'history'}}]})`);
  assert.match(h.element('batchSummary').innerHTML, /Encoding current/);
  assert.match(h.element('batchTargets').innerHTML, /Encoding current/);
  const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
  assert.match(html, /id="batchMaintenanceNote"/);
  assert.match(html, /updated SST servers/);
  assert.match(html, /no separate confirmation of Bucket removal/);
});

test('plan submits selected deployments and limits without Snapshot consent', async () => {
  const h = harness();
  await h.run("runBatchUpgrade('plan')");
  assert.deepEqual(h.calls[0], ['/api/upgrades/plan', {profiles: ['production'], maxRewriteBytes: 512 * 1048576, drainTimeoutSeconds: 30, branch: 'master'}]);
  assert.equal(h.element('startBatchUpgrade').disabled, false);
  h.inputs.forEach(input => input.checked = false);
  await h.run("runBatchUpgrade('plan')");
  assert.equal(h.calls.length, 1);
  assert.match(h.element('batchError').innerHTML, /Choose at least one deployment/);
});

test('a lost Start response causes status recovery instead of a second Start', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'checked',state:'planned',targets:[{profile:'production',state:'ready'}]})`);
  h.context.fetch = async (url, options) => {
    h.calls.push([url, JSON.parse(options.body)]);
    if (url.endsWith('/start')) throw new TypeError('Connection lost');
    return {ok: true, json: async () => ({id: 'checked', state: 'running', targets: [{profile: 'production', state: 'running', job: {jobId: 'accepted', state: 'running'}}]})};
  };
  await h.run("runBatchUpgrade('start')");
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  assert.equal(h.timers.size, 1);
  await h.run('refreshBatchUpgrade(false)');
  assert.deepEqual(h.calls.map(call => call[0]), ['/api/upgrades/start', '/api/upgrades/status']);
  assert.deepEqual(h.calls[0][1], {id: 'checked'});
  assert.match(h.element('batchTargets').innerHTML, /accepted/);
});

test('report text is escaped and blocked Snapshot plans remain visible', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'checked',state:'completed_with_errors',targets:[{profile:'<script>bad</script>',entry:'<img>',url:'<host>',state:'blocked',error:'<b>denied</b>',plan:{strategy:'snapshot'}}]})`);
  const html = h.element('batchTargets').innerHTML;
  assert.doesNotMatch(html, /<script>|<img>|<b>denied/);
  assert.match(html, /&lt;script&gt;/);
  assert.match(html, /Review Snapshot migration separately/);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
});

test('closing monitoring never submits cancellation or another upgrade', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'active',state:'running',targets:[{profile:'production',state:'running'}]}); scheduleBatchUpgradePoll(batchUpgradeView)`);
  assert.equal(h.timers.size, 1);
  await h.run('closeBatchUpgradePage()');
  assert.equal(h.timers.size, 0);
  assert.deepEqual(h.calls.map(call => call[0]), ['get', 'chooser']);
  assert.equal(h.element('batchUpgradeScreen').hidden, true);
});

test('reopening a planned batch restores its reviewed deployments and limits', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'saved',state:'planned',profiles:['staging'],maxRewriteBytes:1073741824,drainTimeoutSeconds:60,targets:[{profile:'staging',state:'ready'}]})`);
  assert.deepEqual(h.inputs.map(input => input.checked), [false, true]);
  assert.equal(h.element('batchLimit').value, 1024);
  assert.equal(h.element('batchDrain').value, 60);
  assert.equal(h.element('startBatchUpgrade').disabled, false);
  h.element('batchLimit').oninput();
  h.run(`renderBatchUpgrade({id:'saved',state:'planned',profiles:['staging'],maxRewriteBytes:1073741824,drainTimeoutSeconds:60,targets:[{profile:'staging',state:'ready'}]})`);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
});

test('an Explorer restart releases stale monitoring and allows a new pre-check', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'lost',state:'running',targets:[{profile:'production',state:'running',job:{jobId:'remote-job',state:'running'}}]})`);
  h.context.fetch = async () => ({ok: false, status: 404, json: async () => ({error: 'Batch not found'})});
  await h.run('refreshBatchUpgrade(false)');
  assert.equal(h.element('checkBatchUpgrade').disabled, false);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  assert.equal(h.timers.size, 0);
  assert.match(h.element('batchError').innerHTML, /Remote jobs may still be running/);
  assert.match(h.element('batchTargets').innerHTML, /remote-job/);
});

test('pending submission immediately shows feedback and disables duplicate Start', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'checked',state:'planned',targets:[{profile:'production',state:'ready'}]})`);
  let acknowledge;
  h.context.fetch = async () => new Promise(resolve => { acknowledge = resolve; });
  const submission = h.run("runBatchUpgrade('start')");
  assert.equal(h.element('startBatchUpgrade').textContent, 'Submitting Upgrade…');
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  assert.match(h.element('batchNote').textContent, /Waiting for the Explorer/);
  acknowledge({ok: true, json: async () => ({id:'checked',state:'running',updatedAt:'2026-11-05T05:00:00Z',targets:[{profile:'production',entry:'parts',state:'running'}]})});
  await submission;
  assert.match(h.element('batchNote').textContent, /production \/ parts/);
  assert.match(h.element('batchNote').textContent, /Waiting for the server/);
  assert.match(h.element('batchLastUpdate').textContent, /Last confirmed/);
});

test('a hung Start times out and recovers status without resubmitting Start', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'checked',state:'planned',targets:[{profile:'production',state:'ready'}]})`);
  h.context.fetch = async (url, options) => {
    h.calls.push([url, JSON.parse(options.body)]);
    if (url.endsWith('/start')) return new Promise((resolve, reject) => options.signal.addEventListener('abort', () => reject(Object.assign(new Error('aborted'), {name:'AbortError'})), {once:true}));
    return {ok:true,json:async () => ({id:'checked',state:'running',targets:[{profile:'production',state:'running'}]})};
  };
  const submission = h.run("runBatchUpgrade('start')");
  [...h.timers.values()][0]();
  await submission;
  assert.match(h.element('batchError').innerHTML, /15 seconds/);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  await h.run('refreshBatchUpgrade(false)');
  assert.deepEqual(h.calls.map(call => call[0]), ['/api/upgrades/start', '/api/upgrades/status']);
});

test('Snapshot activation requires explicit consent for the reviewed batch', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'snapshot',state:'planned',branch:'release',targets:[{profile:'production',url:'server:443#one',state:'snapshot_ready',plan:{strategy:'snapshot',snapshotBranch:'release',snapshotLosses:['old history','other Branches']}}]})`);
  assert.equal(h.element('batchSnapshotReview').hidden, false);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  assert.match(h.element('batchTargets').innerHTML, /old history, other Branches/);
  assert.match(h.element('batchNote').textContent, /Review the losses/);
  h.element('batchSnapshotAccept').checked = true;
  h.element('batchSnapshotAccept').onchange();
  assert.equal(h.element('startBatchUpgrade').disabled, false);
  await h.run("runBatchUpgrade('start')");
  assert.deepEqual(h.calls[0], ['/api/upgrades/start', {id:'snapshot',allowSnapshot:true,snapshotTargets:['server:443#one']}]);
  h.element('batchBranch').oninput();
  assert.equal(h.element('batchSnapshotAccept').checked, false);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
});

test('no eligible targets explains the disabled button', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'none',state:'planned',targets:[{profile:'production',state:'current'},{profile:'staging',state:'blocked',error:'permission denied'}]})`);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  assert.match(h.element('batchNote').textContent, /No Repositories are ready/);
});

test('Snapshot choices appear after asynchronous discovery and only selected targets start', async () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'selection',state:'planning',targets:[]}); renderBatchUpgrade({id:'selection',state:'planned',targets:[{profile:'private',entry:'alice',url:'server#alice',state:'snapshot_ready',plan:{strategy:'snapshot',snapshotBranch:'master',datasets:2}},{profile:'private',entry:'bob',url:'server#bob',state:'snapshot_ready',plan:{strategy:'snapshot'}}]})`);
  assert.match(h.element('batchSnapshotChoices').innerHTML, /private \/ alice/);
  assert.match(h.element('batchSnapshotChoices').innerHTML, /2 Datasets/);
  assert.equal(h.run('batchUpgradeView.snapshotTargets.size'), 2);
  h.element('batchSnapshotAccept').checked = true;
  h.element('batchSnapshotChoices').onchange({target:{value:'server#bob',checked:false}});
  assert.equal(h.element('batchSnapshotAccept').checked, false);
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  h.element('batchSnapshotClear').onclick();
  h.element('batchSnapshotAccept').checked = true;
  h.element('batchSnapshotAccept').onchange();
  assert.equal(h.element('startBatchUpgrade').disabled, true);
  await h.run("runBatchUpgrade('start')");
  assert.equal(h.calls.length, 0);
  h.element('batchSnapshotSelectAll').onclick();
  h.element('batchSnapshotChoices').onchange({target:{value:'server#bob',checked:false}});
  h.element('batchSnapshotAccept').checked = true;
  h.element('batchSnapshotAccept').onchange();
  await h.run("runBatchUpgrade('start')");
  assert.deepEqual(h.calls[0][1], {id:'selection',allowSnapshot:true,snapshotTargets:['server#alice']});
});

test('saved Snapshot completions stay visible after Check All without counting as new migrations', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'recheck',state:'planned',targets:[{profile:'private',entry:'alice',state:'current',plan:{strategy:'history'},job:{plan:{strategy:'snapshot'},state:'completed',jobId:'saved-snapshot',committed:true,backupPath:'/backup.db',updatedAt:'2026-11-05T06:30:48Z'}},{profile:'other',state:'blocked',error:'PermissionDenied'}]})`);
  assert.equal(h.element('batchSnapshotResults').hidden, false);
  assert.match(h.element('batchSnapshotResultList').innerHTML, /Encoding current — latest Snapshot completed/);
  assert.match(h.element('batchSnapshotResultList').innerHTML, /saved-snapshot/);
  assert.match(h.element('batchSnapshotResultList').innerHTML, /activation was committed/);
  assert.match(h.element('batchSummary').innerHTML, /Snapshot completed<b>0<\/b>/);
  h.element('batchTargetFilter').value = 'snapshot';
  h.element('batchTargetFilter').onchange();
  assert.match(h.element('batchTargets').innerHTML, /alice/);
  assert.doesNotMatch(h.element('batchTargets').innerHTML, /PermissionDenied/);
  h.element('batchTargetFilter').value = 'attention';
  h.element('batchTargetFilter').onchange();
  assert.match(h.element('batchTargets').innerHTML, /PermissionDenied/);
  assert.doesNotMatch(h.element('batchTargets').innerHTML, /alice/);
});

test('Snapshot progress shows server counts and completion separates blockers from successes', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'running',state:'running',targets:[{profile:'private',entry:'alice',state:'running',plan:{strategy:'snapshot'},job:{state:'running',phase:'preparing',processed:3,plan:{strategy:'snapshot',namedGraphRevisions:4,datasetRevisions:1,commits:1}}}]})`);
  assert.match(h.element('batchSnapshotResultList').innerHTML, /max="6" value="3"/);
  assert.match(h.element('batchSnapshotResultList').innerHTML, /3 \/ 6 objects/);
  h.run(`renderBatchUpgrade({id:'running',state:'completed_with_errors',targets:[{profile:'private',entry:'alice',state:'completed',plan:{strategy:'snapshot'},job:{state:'completed',plan:{strategy:'snapshot'},committed:true}},{profile:'other',state:'blocked',error:'PermissionDenied'},{profile:'private',entry:'bob',state:'snapshot_ready',plan:{strategy:'snapshot'}}]})`);
  assert.match(h.element('batchNote').textContent, /1 Snapshot migrations/);
  assert.match(h.element('batchNote').textContent, /1 targets need attention; 1 Snapshot targets were not selected/);
  assert.equal(h.element('batchProgressBar').value, 3);
});

test('queued Snapshot does not reuse an old completed job as its progress', () => {
  const h = harness();
  h.run(`renderBatchUpgrade({id:'queued',state:'running',targets:[{profile:'private',entry:'alice',state:'queued',plan:{strategy:'snapshot'},job:{state:'completed',jobId:'old-job',committed:true,plan:{strategy:'snapshot'}}}]})`);
  assert.match(h.element('batchSnapshotResultList').innerHTML, /Queued/);
  assert.doesNotMatch(h.element('batchSnapshotResultList').innerHTML, /old-job|activation was committed/);
});
