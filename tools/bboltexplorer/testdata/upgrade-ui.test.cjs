// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const html = fs.readFileSync(path.join(__dirname, '../web/index.html'), 'utf8');
new vm.Script(html.match(/<script>([\s\S]*?)<\/script>/)[1]);
const start = html.indexOf('    let upgradeView = null;');
const end = html.indexOf('    function setMigrationProgress(');
assert.ok(start >= 0 && end > start);
const script = html.slice(start, end);

function harness() {
  const elements = new Map();
  const calls = [];
  const navigation = [];
  const timers = new Map();
  let timerID = 0;
  const element = id => {
    if (!elements.has(id)) elements.set(id, {
      innerHTML: '', textContent: '', disabled: false, hidden: false,
      value: '', checked: false,
      removeAttribute(name) { delete this[name]; }
    });
    return elements.get(id);
  };
  element('upgradeLimit').value = '512';
  element('upgradeDrain').value = '30';
  element('upgradeBranch').value = 'master';
  const context = vm.createContext({
    AbortController,
    el: element,
    document: {activeElement: null},
    window: {scrollTo() {}},
    state: {currentSource: {connected: true}},
    escapeHTML: value => String(value ?? '').replace(/[&<>'"]/g, char => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', "'": '&#39;', '"': '&quot;'}[char])),
    formatBytes: value => `${value} bytes`,
    setTimeout: (callback, delay) => { timers.set(++timerID, {callback, delay}); return timerID; },
    clearTimeout: id => timers.delete(id),
    showRepositoryChooser: async () => navigation.push('chooser'),
    loadOverview: async () => navigation.push('overview')
  });
  vm.runInContext(script, context);
  const run = code => vm.runInContext(code, context);
  run(`upgradeView = {target:{mode:'remote',profile:'deployed',entry:'parts'},controller:new AbortController(),plan:{needsUpgrade:true},job:null,busy:false,maybeActive:false,timer:null}; updateUpgradeActions(upgradeView)`);
  const respond = callback => {
    context.fetch = async (url, options) => {
      const body = JSON.parse(options.body);
      calls.push([url, body]);
      return callback(url, body, options);
    };
  };
  respond(() => ({ok:true,json:async () => ({jobId:'accepted',state:'running',phase:'queued'})}));
  return {context, calls, navigation, timers, element, run, respond};
}

test('lost single Start recovers the latest job and blocks duplicate submission', async () => {
  const h = harness();
  h.respond(url => {
    if (url.endsWith('/start')) throw new TypeError('Connection lost');
    return {ok:true,json:async () => ({jobId:'accepted',state:'running',phase:'queued'})};
  });
  await h.run("runUpgradeAction('start')");
  assert.equal(h.element('startUpgrade').disabled, true);
  assert.equal(h.element('planUpgrade').disabled, true);
  assert.equal(h.timers.size, 1);
  await h.run("runUpgradeAction('start')");
  assert.equal(h.calls.length, 1);
  await h.run("refreshUpgradeStatus(false, 'unrelated-historical-job')");
  assert.deepEqual(h.calls[1], ['/api/upgrade/status', {mode:'remote',profile:'deployed',entry:'parts',jobId:''}]);
  assert.equal(h.run('upgradeView.maybeActive'), false);
  assert.equal(h.run('upgradeView.job.jobId'), 'accepted');
});

test('a previous completed job cannot confirm a new Start outcome', async () => {
  const h = harness();
  h.run("upgradeView.job = {jobId:'previous',state:'completed'}");
  h.respond(url => {
    if (url.endsWith('/start')) throw new TypeError('Connection lost');
    return {ok:true,json:async () => ({jobId:'previous',state:'completed'})};
  });
  await h.run("runUpgradeAction('start')");
  await h.run('refreshUpgradeStatus()');
  assert.equal(h.run('upgradeView.maybeActive'), true);
  assert.equal(h.element('startUpgrade').disabled, true);
  assert.match(h.element('upgradeError').innerHTML, /still the previous job/);
  assert.equal(h.timers.size, 1);
});

test('a hung Start times out and schedules status recovery', async () => {
  const h = harness();
  h.respond((_url, _body, options) => new Promise((_resolve, reject) => {
    options.signal.addEventListener('abort', () => reject(Object.assign(new Error('aborted'), {name:'AbortError'})), {once:true});
  }));
  const submission = h.run("runUpgradeAction('start')");
  const timeout = [...h.timers.values()].find(timer => timer.delay === 15000);
  assert.ok(timeout);
  timeout.callback();
  await submission;
  assert.match(h.element('upgradeError').innerHTML, /timed out/);
  assert.equal(h.run('upgradeView.maybeActive'), true);
  assert.equal(h.element('startUpgrade').disabled, true);
  assert.equal(h.timers.size, 1);
});

test('definite Start rejection and invalid local options release the controls', async () => {
  const h = harness();
  h.respond(() => ({ok:false,status:403,json:async () => ({error:'Admin required'})}));
  await h.run("runUpgradeAction('start')");
  assert.equal(h.run('upgradeView.maybeActive'), false);
  assert.equal(h.element('planUpgrade').disabled, false);
  assert.equal(h.timers.size, 0);
  h.element('upgradeLimit').value = 'invalid';
  await h.run("runUpgradeAction('start')");
  assert.equal(h.calls.length, 1);
  assert.equal(h.run('upgradeView.maybeActive'), false);
});

test('missing or invalid status reports keep an uncertain Start blocked', async () => {
  for (const response of [
    {ok:false,status:404,json:async () => ({error:'No job recorded'})},
    {ok:true,json:async () => ({jobId:'accepted',state:'unknown'})}
  ]) {
    const h = harness();
    h.respond(url => {
      if (url.endsWith('/start')) throw new TypeError('Connection lost');
      return response;
    });
    await h.run("runUpgradeAction('start')");
    await h.run('refreshUpgradeStatus()');
    assert.equal(h.run('upgradeView.maybeActive'), true);
    assert.equal(h.element('startRemoteSnapshot').disabled, true);
    assert.equal(h.timers.size, 1);
  }
});

test('closing an in-flight Start stops monitoring and returns to the chooser', async () => {
  const h = harness();
  h.respond((_url, _body, options) => new Promise((_resolve, reject) => {
    options.signal.addEventListener('abort', () => reject(Object.assign(new Error('aborted'), {name:'AbortError'})), {once:true});
  }));
  const submission = h.run("runUpgradeAction('start')");
  await h.run('closeUpgradePage()');
  await submission;
  assert.deepEqual(h.navigation, ['chooser']);
  assert.equal(h.calls.length, 1);
  assert.equal(h.timers.size, 0);
  assert.equal(h.run('upgradeView'), null);
});

test('Snapshot activation uses the same uncertain-Start recovery', async () => {
  const h = harness();
  h.respond(() => { throw new TypeError('Connection lost'); });
  await h.run("runUpgradeAction('start', {allowSnapshot:true,snapshotPlanHash:'reviewed',branch:'release'})");
  assert.equal(h.calls[0][1].snapshotPlanHash, 'reviewed');
  assert.equal(h.calls[0][1].branch, 'release');
  assert.equal(h.element('startRemoteSnapshot').disabled, true);
  assert.equal(h.run('upgradeView.maybeActive'), true);
});

test('backup results explain how to restore matching maintenance state', () => {
  const h = harness();
  h.run(`upgradeView.job = {jobId:'completed',state:'completed',backupPath:'D:/repos/one/.sst-maintenance/completed/backup.db'}; renderUpgradeJob(upgradeView)`);
  assert.match(h.element('upgradeJobResult').innerHTML, /\.sst-maintenance\/completed\/backup.db/);
  assert.match(h.element('upgradeJobResult').innerHTML, /state-backup.db/);
  assert.match(h.element('upgradeJobResult').innerHTML, /restore that file together with backup.db/);
});
