// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

let batchUpgradeView = null;
const batchRequestTimeoutMs = 15000;
const batchActiveStates = new Set(['planning', 'running']);
const batchFinishedTargets = new Set(['current', 'blocked', 'completed', 'failed', 'unknown']);
const batchTargetLabels = {
  pending: 'Waiting', checking: 'Checking', ready: 'Ready', current: 'Encoding current',
  blocked: 'Needs attention', queued: 'Queued', running: 'Upgrading',
  completed: 'Completed', failed: 'Failed', unknown: 'Outcome needs checking', snapshot_ready: 'Snapshot confirmation required'
};
const snapshotTargetKey = target => target.url || `${target.profile}#${target.entry || 'default'}`;
const batchSnapshotStrategy = target => (target.plan?.strategy || target.job?.plan?.strategy) === 'snapshot';

function updateBatchUpgradeActions() {
  const view = batchUpgradeView;
  if (!view) return;
  const active = batchActiveStates.has(view.report?.state) || view.maybeActive;
  const locked = view.busy || active;
  const selected = [...el('batchProfiles').querySelectorAll('input:checked')];
  el('checkBatchUpgrade').disabled = locked || selected.length === 0;
  const canUpgrade = (view.report?.targets || []).some(target => target.state === 'ready' || target.state === 'snapshot_ready' && el('batchSnapshotAccept').checked && view.snapshotTargets?.has(snapshotTargetKey(target)));
  el('startBatchUpgrade').disabled = locked || view.selectionChanged || view.report?.state !== 'planned' || !canUpgrade;
  el('startBatchUpgrade').textContent = view.busyAction === 'start' ? 'Submitting Upgrade…' : 'Upgrade All Ready';
  el('checkBatchUpgrade').textContent = view.busyAction === 'plan' || view.report?.state === 'planning' ? 'Checking…' : 'Check All';
  el('refreshBatchUpgrade').disabled = view.busy;
  el('exportBatchUpgrade').disabled = !view.report;
  ['batchSelectAll', 'batchLimit', 'batchDrain', 'batchBranch', 'batchSnapshotAccept'].forEach(id => el(id).disabled = locked);
  ['batchSnapshotAccept', 'batchSnapshotSelectAll', 'batchSnapshotClear'].forEach(id => el(id).disabled = locked || view.report?.state !== 'planned');
  el('batchSnapshotChoices').querySelectorAll('input').forEach(input => input.disabled = locked || view.report?.state !== 'planned');
  el('batchProfiles').querySelectorAll('input').forEach(input => input.disabled = locked);
}

function batchSelectionChanged() {
  const view = batchUpgradeView;
  if (!view) return;
  view.selectionChanged = true;
  el('batchSnapshotAccept').checked = false;
  const inputs = [...el('batchProfiles').querySelectorAll('input')];
  el('batchSelectAll').checked = inputs.length > 0 && inputs.every(input => input.checked);
  el('batchSelectAll').indeterminate = inputs.some(input => input.checked) && !el('batchSelectAll').checked;
  el('batchNote').textContent = 'The deployment selection or limits changed. Check All again before starting.';
  updateBatchUpgradeActions();
}

function renderBatchUpgrade(report) {
  const view = batchUpgradeView;
  if (!view) return;
  const restore = view.report?.id !== report.id || view.restoreSelection;
  if (restore) {
    if (Array.isArray(report.profiles)) {
      el('batchProfiles').querySelectorAll('input').forEach(input => input.checked = report.profiles.includes(input.value));
      const inputs = [...el('batchProfiles').querySelectorAll('input')];
      el('batchSelectAll').checked = inputs.length > 0 && inputs.every(input => input.checked);
      el('batchSelectAll').indeterminate = inputs.some(input => input.checked) && !el('batchSelectAll').checked;
    }
    if (Number(report.maxRewriteBytes) > 0) el('batchLimit').value = Number(report.maxRewriteBytes) / 1048576;
    if (Number(report.drainTimeoutSeconds) > 0) el('batchDrain').value = report.drainTimeoutSeconds;
    el('batchBranch').value = report.branch || 'master';
    el('batchSnapshotAccept').checked = !!report.snapshotApproved;
    view.selectionChanged = false;
    view.restoreSelection = false;
  }
  const justPlanned = view.report?.state === 'planning' && report.state === 'planned';
  view.report = report;
  const targets = report.targets || [];
  if (restore || justPlanned || !view.snapshotTargets) {
    view.snapshotTargets = new Set(report.snapshotTargets || targets.filter(target => target.state === 'snapshot_ready').map(snapshotTargetKey));
  }
  const count = state => targets.filter(target => state.includes(target.state)).length;
  const ready = count(['ready', 'queued']);
  const completed = count(['completed']);
  const current = count(['current']);
  const attention = count(['blocked', 'failed', 'unknown']);
  const snapshots = count(['snapshot_ready']);
  el('batchSnapshotReview').hidden = !snapshots;
  el('batchSnapshotChoices').innerHTML = targets.filter(target => target.state === 'snapshot_ready').map(target => {
    const plan = target.plan || {};
    return `<div class="batch-profile"><label class="checkbox"><input type="checkbox" value="${escapeHTML(snapshotTargetKey(target))}" ${view.snapshotTargets.has(snapshotTargetKey(target)) ? 'checked' : ''}>${escapeHTML(target.profile)} / ${escapeHTML(target.entry || 'default')}</label><div class="subtle">Branch: ${escapeHTML(plan.snapshotBranch || report.branch || 'master')} · ${escapeHTML(plan.datasets || 0)} Datasets · ${escapeHTML(plan.namedGraphRevisions || 0)} NamedGraphRevisions</div><div>Omitted from active data: ${escapeHTML((plan.snapshotLosses || []).join(', ') || 'Old RDF Commit history, other Branches, previous Repository Logs')}.</div></div>`;
  }).join('');
  if (report.snapshotApproved) el('batchSnapshotAccept').checked = true;
  const snapshotCompleted = targets.filter(target => target.state === 'completed' && batchSnapshotStrategy(target)).length;
  el('batchSummary').innerHTML = [['Repositories', targets.length], ['Ready / queued', ready], ['Snapshot review', snapshots], ['Snapshot completed', snapshotCompleted], ['Completed', completed], ['Encoding current', current], ['Need attention', attention]]
    .map(([label, value]) => `<div>${label}<b>${value}</b></div>`).join('');
  const notes = {
    planning: 'Discovering deployments and checking each Repository. No upgrades have started.',
    planned: 'Pre-check complete. Upgrade All Ready starts only the ready targets listed below. Targets needing attention remain unchanged.',
    running: 'The Explorer is processing the queue. Closing this page stops monitoring; keep the Explorer process running.',
    completed: 'Batch completed. Review the results and Checkout again in clients whose Repository changed.',
    completed_with_errors: 'Batch finished with targets needing attention. Review each result, resolve the reported issues, then Check All again.',
    interrupted: 'The queue stopped because an upgrade outcome could not be confirmed. A remote job may still be running. Check All again to recover its status before continuing.'
  };
  el('batchNote').textContent = notes[report.state] || report.state;
  if (report.state === 'completed' || report.state === 'completed_with_errors') {
    el('batchNote').textContent = `Batch finished: ${snapshotCompleted} Snapshot migrations and ${completed - snapshotCompleted} history upgrades/recoveries completed; ${current} encoding current; ${attention} targets need attention; ${snapshots} Snapshot targets were not selected. Review the results below.`;
  }
  if (report.state === 'planned' && !ready) {
    el('batchNote').textContent = snapshots ? `${snapshots} Repositories require Snapshot migration. Review the losses and confirm below to include them in the upgrade.` : attention ? 'No Repositories are ready to upgrade. Review the targets needing attention below.' : 'No Repositories need an upgrade. The discovered Repositories already use the current format.';
  }
  const activeTarget = targets.find(target => target.state === 'running');
  if (report.state === 'running' && activeTarget) {
    const job = activeTarget.job;
    const phase = job?.state === 'running' ? upgradePhases[job.phase] || job.phase || 'Waiting for server progress' : 'Waiting for the server to accept the upgrade';
    el('batchNote').textContent = `${activeTarget.profile} / ${activeTarget.entry || 'default'}: ${phase}. Other ready targets remain queued; keep the Explorer running.`;
  }
  const checking = targets.find(target => target.state === 'checking');
  if (report.state === 'planning' && checking) el('batchNote').textContent = `Checking ${checking.profile} / ${checking.entry || 'default'}: inspecting its stored history. No upgrade has been started by this check.`;
  el('batchLastUpdate').textContent = `${report.updatedAt ? 'Last confirmed queue update: ' + new Date(report.updatedAt).toLocaleString() : ''}${view.lastContactAt ? ' · Last contact with Explorer: ' + view.lastContactAt.toLocaleString() : ''}`;
  el('batchError').innerHTML = report.error ? `<div class="error">${escapeHTML(report.error)}</div>` : '';
  const finished = targets.filter(target => batchFinishedTargets.has(target.state) || !batchActiveStates.has(report.state) && target.state === 'snapshot_ready').length;
  const checked = targets.filter(target => target.state !== 'pending' && target.state !== 'checking').length;
  el('batchProgress').hidden = !targets.length;
  el('batchProgressLabel').textContent = report.state === 'planning' ? `${checked} / ${targets.length} discovered Repositories checked (discovery continues)` : `${finished} / ${targets.length} finished or require attention`;
  const bar = el('batchProgressBar');
  bar.max = Math.max(1, targets.length);
  bar.value = report.state === 'planning' ? checked : finished;
  const snapshotResults = targets.filter(target => target.job?.plan?.strategy === 'snapshot' || target.plan?.strategy === 'snapshot' && ['queued', 'running', 'completed', 'failed', 'unknown'].includes(target.state))
    .sort((a, b) => new Date(b.job?.updatedAt || 0) - new Date(a.job?.updatedAt || 0));
  el('batchSnapshotResults').hidden = !snapshotResults.length;
  el('batchSnapshotResultNote').textContent = 'Current batch results and the latest saved Snapshot jobs are listed here. Encoding current describes the stored SST format.';
  el('batchSnapshotResultList').innerHTML = snapshotResults.map(target => {
    const previous = !batchSnapshotStrategy(target) || ['current', 'snapshot_ready', 'blocked', 'checking'].includes(target.state);
    const job = !previous && ['queued', 'running'].includes(target.state) && target.job?.state !== 'running' ? null : target.job;
    const phase = previous ? `${target.state === 'current' ? 'Encoding current — ' : 'Previous job — '}latest Snapshot ${job?.state || 'status unknown'}` : target.state === 'queued' ? 'Queued' : target.state === 'running' ? job?.state === 'running' ? upgradePhases[job.phase] || job.phase : 'Waiting for server acknowledgement' : job?.state === 'completed' ? 'Snapshot completed' : job?.state || batchTargetLabels[target.state];
    const total = Number(job?.plan?.namedGraphRevisions || 0) + Number(job?.plan?.datasetRevisions || 0) + Number(job?.plan?.commits || 0);
    let progress = '';
    if (!previous && (target.state === 'running' || target.state === 'queued')) progress = `<progress aria-label="Snapshot progress" ${job?.phase === 'preparing' && total ? `max="${total}" value="${Number(job.processed || 0)}"` : ''}></progress>${job?.phase === 'preparing' && total ? `<span>${escapeHTML(job.processed || 0)} / ${total} objects</span>` : ''}`;
    return `<div class="migration-progress"><b>${escapeHTML(target.profile)} / ${escapeHTML(target.entry || 'default')}</b><div>${escapeHTML(phase)}${job?.updatedAt ? ' · ' + escapeHTML(new Date(job.updatedAt).toLocaleString()) : ''}</div>${progress}${job?.jobId ? `<div class="subtle">Job ${escapeHTML(job.jobId)}</div>` : ''}${target.error || job?.error ? `<div class="error">${escapeHTML(target.error || job.error)}</div>` : ''}${job?.committed ? '<div>RDF data activation was committed.</div>' : ''}${job?.indexRebuildRequired ? '<div class="warning">Search index recovery is required.</div>' : ''}${job?.backupPath ? `<div class="subtle">Backup: <code>${escapeHTML(job.backupPath)}</code></div>` : ''}</div>`;
  }).join('');
  const filter = el('batchTargetFilter').value || 'all';
  const visibleTargets = targets.filter(target => filter === 'all' || filter === 'snapshot' && (target.plan?.strategy === 'snapshot' || target.job?.plan?.strategy === 'snapshot') || filter === 'attention' && ['blocked', 'failed', 'unknown', 'snapshot_ready'].includes(target.state) || filter === 'active' && ['checking', 'queued', 'running'].includes(target.state));
  el('batchTargets').innerHTML = visibleTargets.length ? visibleTargets.map(target => {
    const job = target.job;
    const plan = target.plan || job?.plan;
    const scope = plan ? `<b>${target.state === 'current' ? 'Encoding current' : plan.strategy === 'snapshot' ? 'Snapshot' : 'Full history'}</b><br>${Number(plan.namedGraphRevisions || 0).toLocaleString()} NamedGraphRevisions · ${Number(plan.commits || 0).toLocaleString()} Commits<br>${escapeHTML(formatBytes(Number(plan.estimatedRewriteBytes || 0)))} estimated rewrite${target.state === 'current' && job?.plan?.strategy === 'snapshot' ? '<br>Latest job: Snapshot ' + escapeHTML(job.state) : ''}` : '—';
    let detail = target.state === 'running' && job?.state !== 'running' ? '<div>Waiting for the server to accept the upgrade…</div>' : '';
    if (job) detail += `<div>${['queued', 'running'].includes(target.state) && job.state !== 'running' ? 'Previous job: ' : ''}${escapeHTML(upgradePhases[job.phase] || job.phase || job.state)}</div><div class="subtle">Job ${escapeHTML(job.jobId)}</div>`;
    const total = Number(job?.plan?.namedGraphRevisions || 0) + Number(job?.plan?.datasetRevisions || 0) + Number(job?.plan?.commits || 0);
    if (job?.phase === 'preparing' && total > 0) detail += `<div>${escapeHTML(job.processed || 0)} / ${total} objects</div>`;
    if (target.state === 'ready' && job?.state === 'running') detail += '<div class="subtle">The existing job will be monitored.</div>';
    if (job?.backupPath) detail += `<div class="subtle">Backup: <code>${escapeHTML(job.backupPath)}</code></div>`;
    if (job?.hashMappingPath) detail += `<div class="subtle">Hash mapping: <code>${escapeHTML(job.hashMappingPath)}</code></div>`;
    if (job?.indexRebuildRequired) detail += '<div class="warning">Search index recovery is required. See the job report.</div>';
    if (target.error) detail += `<div class="error">${escapeHTML(target.error)}</div>`;
    if (plan?.strategy === 'snapshot') {
      detail += `<div class="warning"><b>Snapshot Branch: ${escapeHTML(plan.snapshotBranch || report.branch || 'master')}</b><div>Omitted from active data: ${escapeHTML((plan.snapshotLosses || []).join(', ') || 'Old RDF Commit history, other Branches, and previous Repository Logs')}.</div>${target.state === 'blocked' ? '<div>Review Snapshot migration separately in Upgrade Repository.</div>' : '<div>Activation requires explicit confirmation for this reviewed batch.</div>'}</div>`;
    }
    if (job || plan) detail += `<details><summary>Full report</summary><pre><code>${escapeHTML(JSON.stringify({plan: target.plan, job}, null, 2))}</code></pre></details>`;
    return `<tr><td><b>${escapeHTML(target.profile)}</b><div>${escapeHTML(target.entry || 'default')}</div><div class="subtle">${escapeHTML(target.url)}</div></td><td><span class="kind">${escapeHTML(batchTargetLabels[target.state] || target.state)}</span></td><td>${scope}</td><td>${detail || '—'}</td></tr>`;
  }).join('') : '<tr><td colspan="4">No Repositories match this view.</td></tr>';
  updateBatchUpgradeActions();
}

async function postBatchUpgrade(view, action, body) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  if (view.controller.signal.aborted) abort();
  else view.controller.signal.addEventListener('abort', abort, {once: true});
  let timedOut = false;
  const timeout = setTimeout(() => { timedOut = true; controller.abort(); }, batchRequestTimeoutMs);
  try {
    const response = await fetch(`/api/upgrades/${action}`, {
      method: 'POST', headers: {'Content-Type': 'application/json'},
      signal: controller.signal, body: JSON.stringify(body)
    });
    const data = await response.json();
    if (!response.ok) {
      const error = new Error(data.error || response.statusText);
      error.status = response.status;
      throw error;
    }
    view.lastContactAt = new Date();
    return data;
  } catch (error) {
    if (timedOut) throw new Error('The Explorer did not respond within 15 seconds. Remote jobs may still be running.');
    throw error;
  } finally {
    clearTimeout(timeout);
    view.controller.signal.removeEventListener('abort', abort);
  }
}

function scheduleBatchUpgradePoll(view) {
  clearTimeout(view.timer);
  if (view === batchUpgradeView && (batchActiveStates.has(view.report?.state) || view.maybeActive)) {
    view.timer = setTimeout(() => refreshBatchUpgrade(false), 1500);
  }
}

async function refreshBatchUpgrade(latest = false) {
  const view = batchUpgradeView;
  if (!view || view.busy) return;
  view.busy = true;
  clearTimeout(view.timer);
  updateBatchUpgradeActions();
  try {
    const report = await postBatchUpgrade(view, 'status', {id: latest || view.pollLatest ? '' : view.report?.id || ''});
    if (view !== batchUpgradeView) return;
    view.maybeActive = false;
    view.pollLatest = false;
    if (latest) view.restoreSelection = true;
    renderBatchUpgrade(report);
  } catch (error) {
    if (view !== batchUpgradeView || error.name === 'AbortError') return;
    if (error.status === 404) {
      view.maybeActive = false;
      view.pollLatest = false;
      if (view.report) {
        renderBatchUpgrade({...view.report, state: 'interrupted', error: 'The Explorer no longer has this batch. Remote jobs may still be running. Check All again to recover their status.', targets: (view.report.targets || []).map(target => target.state === 'running' ? {...target, state: 'unknown'} : target)});
      } else el('batchNote').textContent = 'Select deployments and Check All to prepare the first batch.';
    } else el('batchError').innerHTML = `<div class="error">${escapeHTML(error.message)}${view.maybeActive ? ' The request may have been accepted. Refresh status before starting another batch.' : ''}</div>`;
  } finally {
    if (view === batchUpgradeView) {
      view.busy = false;
      view.busyAction = null;
      updateBatchUpgradeActions();
      scheduleBatchUpgradePoll(view);
    }
  }
}

async function runBatchUpgrade(action) {
  const view = batchUpgradeView;
  if (!view || view.busy) return;
  let body;
  if (action === 'plan') {
    const profiles = [...el('batchProfiles').querySelectorAll('input:checked')].map(input => input.value);
    const maxRewriteBytes = Number(el('batchLimit').value) * 1048576;
    const drainTimeoutSeconds = Number(el('batchDrain').value);
    if (!profiles.length || !Number.isSafeInteger(maxRewriteBytes) || maxRewriteBytes <= 0 || !Number.isInteger(drainTimeoutSeconds) || drainTimeoutSeconds <= 0 || drainTimeoutSeconds > 86400) {
      el('batchError').innerHTML = '<div class="error">Choose at least one deployment and enter valid upgrade limits.</div>';
      return;
    }
    const branch = el('batchBranch').value.trim() || 'master';
    body = {profiles, maxRewriteBytes, drainTimeoutSeconds, branch};
  } else {
    if (!view.report || view.selectionChanged || view.report.state !== 'planned') return;
    body = {id: view.report.id};
    if (el('startBatchUpgrade').disabled) return;
    if (el('batchSnapshotAccept').checked && view.snapshotTargets?.size) {
      body.allowSnapshot = true;
      body.snapshotTargets = (view.report.targets || []).filter(target => target.state === 'snapshot_ready' && view.snapshotTargets.has(snapshotTargetKey(target))).map(snapshotTargetKey);
    }
  }
  view.busy = true;
  view.busyAction = action;
  view.maybeActive = true;
  clearTimeout(view.timer);
  el('batchError').innerHTML = '';
  el('batchNote').textContent = action === 'start'
    ? 'Submitting the upgrade request. Waiting for the Explorer to acknowledge the queue…'
    : 'Submitting the pre-check request. Waiting for the Explorer to discover the selected deployments…';
  updateBatchUpgradeActions();
  try {
    const report = await postBatchUpgrade(view, action, body);
    if (view !== batchUpgradeView) return;
    view.maybeActive = false;
    view.selectionChanged = false;
    renderBatchUpgrade(report);
  } catch (error) {
    if (view !== batchUpgradeView || error.name === 'AbortError') return;
    // A lost response can follow an accepted mutation. Query status, never
    // resend Start automatically or assume that a remote job was canceled.
    view.maybeActive = !error.status || error.status >= 500 || error.status === 409;
    view.pollLatest = error.status === 409;
    if (action === 'plan' && view.maybeActive) view.report = null;
    el('batchError').innerHTML = `<div class="error">${escapeHTML(error.message)}${view.maybeActive ? ' Refreshing the accepted batch status; keep the Explorer running.' : ''}</div>`;
  } finally {
    if (view === batchUpgradeView) {
      view.busy = false;
      view.busyAction = null;
      updateBatchUpgradeActions();
      scheduleBatchUpgradePoll(view);
    }
  }
}

async function showBatchUpgradePage() {
  if (batchUpgradeView) {
    clearTimeout(batchUpgradeView.timer);
    batchUpgradeView.controller.abort();
  }
  const view = {controller: new AbortController(), report: null, busy: true, maybeActive: false, selectionChanged: false, timer: null};
  batchUpgradeView = view;
  el('connectScreen').hidden = true;
  el('explorerHeader').hidden = true;
  el('explorerMain').hidden = true;
  el('batchUpgradeScreen').hidden = false;
  el('batchProfiles').textContent = 'Loading configured deployments…';
  el('batchTargets').innerHTML = '<tr><td colspan="4">No batch loaded.</td></tr>';
  el('batchSummary').innerHTML = '';
  el('batchLastUpdate').textContent = '';
  el('batchSnapshotReview').hidden = true;
  el('batchSnapshotAccept').checked = false;
  el('batchSnapshotResults').hidden = true;
  el('batchTargetFilter').value = 'all';
  el('batchProgress').hidden = true;
  el('batchError').innerHTML = '';
  el('batchNote').textContent = 'Loading the latest batch…';
  el('batchSelectAll').checked = true;
  el('batchSelectAll').indeterminate = false;
  window.scrollTo(0, 0);
  updateBatchUpgradeActions();
  try {
    const profiles = await getJSON('/api/remote-profiles');
    if (view !== batchUpgradeView) return;
    el('batchProfiles').innerHTML = profiles.map(profile => `<div class="batch-profile"><label class="checkbox"><input type="checkbox" value="${escapeHTML(profile.name)}" checked>${escapeHTML(profile.name)} · ${profile.type === 'super' ? 'All Repository Entries' : 'Single Repository'}</label><div class="subtle">${escapeHTML(profile.url)}</div></div>`).join('') || '<p class="subtle">No remote deployments are configured.</p>';
    el('batchProfiles').querySelectorAll('input').forEach(input => input.onchange = batchSelectionChanged);
  } catch (error) {
    if (view === batchUpgradeView) {
      el('batchProfiles').textContent = 'Deployment configuration unavailable.';
      el('batchError').innerHTML = `<div class="error">${escapeHTML(error.message)}</div>`;
    }
  } finally {
    if (view === batchUpgradeView) {
      view.busy = false;
      await refreshBatchUpgrade(true);
    }
  }
}

async function closeBatchUpgradePage() {
  const view = batchUpgradeView;
  if (!view) return;
  clearTimeout(view.timer);
  view.controller.abort();
  batchUpgradeView = null;
  el('batchUpgradeScreen').hidden = true;
  el('explorerHeader').hidden = false;
  el('explorerMain').hidden = false;
  try {
    const source = await getJSON('/api/source');
    state.currentSource = source;
    if (!source.connected || source.upgradePending) await showRepositoryChooser();
    else await loadOverview();
  } catch (error) {
    showError(error);
    await showRepositoryChooser();
  }
  window.scrollTo(0, 0);
}

el('manageBatchUpgrade').onclick = showBatchUpgradePage;
el('batchUpgradeRepositories').onclick = showBatchUpgradePage;
el('closeBatchUpgrade').onclick = closeBatchUpgradePage;
el('checkBatchUpgrade').onclick = () => runBatchUpgrade('plan');
el('startBatchUpgrade').onclick = () => runBatchUpgrade('start');
el('refreshBatchUpgrade').onclick = () => refreshBatchUpgrade(true);
el('batchSelectAll').onchange = () => {
  el('batchProfiles').querySelectorAll('input').forEach(input => input.checked = el('batchSelectAll').checked);
  batchSelectionChanged();
};
['batchLimit', 'batchDrain', 'batchBranch'].forEach(id => el(id).oninput = batchSelectionChanged);
el('batchSnapshotAccept').onchange = updateBatchUpgradeActions;
function selectBatchSnapshotTargets(values) {
  const view = batchUpgradeView;
  if (!view || view.busy || view.report?.state !== 'planned') return;
  const eligible = new Set(view.report.targets.filter(target => target.state === 'snapshot_ready').map(snapshotTargetKey));
  view.snapshotTargets = new Set(values.filter(value => eligible.has(value)));
  el('batchSnapshotAccept').checked = false;
  renderBatchUpgrade(view.report);
}
el('batchSnapshotChoices').onchange = event => {
  const view = batchUpgradeView;
  if (!view || !event.target) return;
  const values = new Set(view.snapshotTargets);
  if (event.target.checked) values.add(event.target.value); else values.delete(event.target.value);
  selectBatchSnapshotTargets([...values]);
};
el('batchSnapshotSelectAll').onclick = () => selectBatchSnapshotTargets((batchUpgradeView?.report?.targets || []).filter(target => target.state === 'snapshot_ready').map(snapshotTargetKey));
el('batchSnapshotClear').onclick = () => selectBatchSnapshotTargets([]);
el('batchTargetFilter').onchange = () => { if (batchUpgradeView?.report) renderBatchUpgrade(batchUpgradeView.report); };
el('exportBatchUpgrade').onclick = () => {
  const report = batchUpgradeView?.report;
  if (!report) return;
  const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], {type: 'application/json'}));
  const link = document.createElement('a');
  link.href = url;
  link.download = `repository-upgrade-${report.id}.json`;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
};
