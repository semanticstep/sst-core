// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

let branchDiffView = null;
let branchDiffController = null;
const branchDiffLabels = {added:'Added', removed:'Removed', changed:'Revision changed', imports:'Import revisions changed', unchanged:'Unchanged'};

function resetBranchDiff() {
  clearTimeout(branchDiffView?.rowTimer);
  branchDiffController?.abort();
  branchDiffController = null;
  branchDiffView = null;
  el('branchDiffPanel').hidden = true;
  el('branchDiffEntry').hidden = true;
}

function syncBranchDiff() {
  const eligible = state.path.length === 2 && state.path[0].display === 'ds';
  if (!eligible || branchDiffView && (branchDiffView.source !== state.inspectionSource || branchDiffView.key !== state.path[1].raw || branchDiffView.tx !== state.transactionId)) resetBranchDiff();
  el('branchDiffEntry').hidden = !eligible;
}

function branchDiffUUID(raw) {
  const hex = [...Uint8Array.from(atob(raw.replace(/-/g,'+').replace(/_/g,'/')), char => char.charCodeAt(0))].map(value => value.toString(16).padStart(2,'0')).join('');
  return `${hex.slice(0,8)}-${hex.slice(8,12)}-${hex.slice(12,16)}-${hex.slice(16,20)}-${hex.slice(20)}`;
}

function branchDiffQuery(action, view = branchDiffView) {
  const query = new URLSearchParams({action, source:view.source, dataset:view.dataset, tx:view.tx});
  if (action === 'overview') {
    query.set('from',el('branchDiffFrom').value);
    query.set('to',el('branchDiffTo').value);
  }
  if (action === 'detail') {
    query.set('from',view.overview.from.branch);
    query.set('to',view.overview.to.branch);
    query.set('fromCommit',view.overview.from.commit);
    query.set('toCommit',view.overview.to.commit);
    query.set('graph',view.graph.id);
  }
  return query;
}

function branchDiffError(message) {
  el('branchDiffError').textContent = message;
  el('branchDiffError').hidden = !message;
}

function branchDiffBusy(busy, message = '') {
  el('branchDiffStatus').ariaBusy = String(busy);
  el('branchDiffStatus').textContent = message;
  el('cancelBranchDiff').disabled = !busy;
  el('runBranchDiff').disabled = busy || !branchDiffView?.ready;
  for (const id of ['branchDiffFrom','branchDiffTo','swapBranchDiff']) el(id).disabled = busy;
}

async function branchDiffRequest(query, message, receive) {
  branchDiffController?.abort();
  const controller = branchDiffController = new AbortController();
  const view = branchDiffView;
  const current = () => controller === branchDiffController && view === branchDiffView && view.source === state.inspectionSource;
  branchDiffError('');
  branchDiffBusy(true,message);
  const timer = setTimeout(() => controller.abort(),100000);
  try {
    const response = await fetch(`/api/branch-diff?${query}`,{signal:controller.signal});
    const data = await response.json();
    if (!current()) return;
    if (!response.ok) throw new Error(data.error || response.statusText);
    if (data.transactionId !== view.tx) throw new Error('Repository changed; reload the Dataset and compare again.');
    receive(data);
  } catch (error) {
    if (current()) branchDiffError(controller.signal.aborted ? 'Comparison cancelled or timed out. Retry, or reload the Dataset if it has changed.' : error.message);
  } finally {
    clearTimeout(timer);
    if (current()) { branchDiffController = null; branchDiffBusy(false); }
  }
}

async function openBranchDiff() {
  resetBranchDiff();
  if (state.path.length !== 2 || state.path[0].display !== 'ds') return;
  branchDiffView = {source:state.inspectionSource, key:state.path[1].raw, dataset:branchDiffUUID(state.path[1].raw), tx:state.transactionId, ready:false};
  el('branchDiffPanel').hidden = false;
  el('branchDiffEntry').hidden = false;
  el('branchDiffDataset').textContent = state.datasetIRI || `Dataset ${branchDiffView.dataset}`;
  el('branchDiffOverview').hidden = true;
  el('branchDiffDetail').hidden = true;
  el('branchDiffFrom').innerHTML = '';
  el('branchDiffTo').innerHTML = '';
  el('branchDiffUnchanged').checked = false;
  el('branchDiffPanel').scrollIntoView?.({block:'start'});
  await branchDiffRequest(branchDiffQuery('branches'),'Loading all Branches…',data => {
    const options = data.branches.map(tip => `<option value="${escapeHTML(tip.branch)}">${escapeHTML(tip.branch)}</option>`).join('');
    el('branchDiffFrom').innerHTML = options;
    el('branchDiffTo').innerHTML = options;
    if (data.branches.length > 1) {
      el('branchDiffFrom').value = data.branches.some(tip => tip.branch === 'master') ? 'master' : data.branches[0].branch;
      el('branchDiffTo').value = data.branches.find(tip => tip.branch !== el('branchDiffFrom').value).branch;
      branchDiffView.ready = true;
    } else branchDiffError('At least two Branches are required for this Dataset.');
  });
}

function branchDiffCell(value, extra = '') { return `<td><code data-copy-value ${extra}>${escapeHTML(value || '—')}</code></td>`; }

function renderBranchDiffOverview() {
  const data = branchDiffView.overview;
  const counts = {added:0,removed:0,changed:0,imports:0,unchanged:0};
  for (const graph of data.graphs) counts[graph.status]++;
  el('branchDiffCounts').textContent = `${counts.added} added · ${counts.removed} removed · ${counts.changed} Revision changed · ${counts.imports} import revisions changed · ${counts.unchanged} unchanged`;
  const graphs = data.graphs.filter(graph => graph.status !== 'unchanged' || el('branchDiffUnchanged').checked);
  el('branchDiffGraphs').innerHTML = graphs.map(graph => `<tr class="clickable" data-graph="${escapeHTML(graph.id)}" aria-selected="${branchDiffView.graph?.id === graph.id}" tabindex="0">${branchDiffCell(graph.iri)}<td>${graph.role}</td><td>${branchDiffLabels[graph.status]}</td></tr>`).join('') || '<tr><td colspan="3" class="subtle">No changed NamedGraphs. Enable “Show unchanged” to browse the snapshots.</td></tr>';
}

async function compareDatasetBranches(event) {
  event?.preventDefault();
  if (!branchDiffView?.ready) return;
  clearTimeout(branchDiffView.rowTimer);
  branchDiffView.overview = null;
  branchDiffView.graph = null;
  el('branchDiffOverview').hidden = true;
  el('branchDiffDetail').hidden = true;
  await branchDiffRequest(branchDiffQuery('overview'),'Resolving both snapshots and checking direct imports and flattened indexes…',data => {
    branchDiffView.overview = data;
    el('branchDiffDataset').textContent = data.datasetIRI;
    el('branchDiffSnapshots').innerHTML = [data.from,data.to].map((tip,index) => `<div><span>${index === 0 ? 'A' : 'B'}: ${escapeHTML(tip.branch)}</span><span class="subtle"> · Commit</span> <code class="hash-value" data-copy-value>${escapeHTML(tip.commit)}</code><span class="subtle"> · DatasetRevision</span> <code class="hash-value" data-copy-value>${escapeHTML(tip.revision)}</code></div>`).join('');
    if (data.from.revision === data.to.revision) el('branchDiffSnapshots').innerHTML += `<p class="subtle">The Dataset contents are identical.${data.from.commit !== data.to.commit ? ' The Commits differ.' : ''}</p>`;
    el('branchDiffOverview').hidden = false;
    renderBranchDiffOverview();
  });
}

function renderBranchDiffImports(graph) {
  el('branchDiffImports').innerHTML = graph.imports.length ? `<h4>Direct import changes (DatasetRevision)</h4><div class="table-wrap"><table><thead><tr><th>Imported NamedGraph IRI</th><th>Change</th><th>A</th><th>B</th></tr></thead><tbody>${graph.imports.map(change => `<tr>${branchDiffCell(change.iri)}<td>${change.status === 'changed' ? 'Revision changed' : branchDiffLabels[change.status]}</td>${branchDiffCell(change.from,'class="hash-value"')}${branchDiffCell(change.to,'class="hash-value"')}</tr>`).join('')}</tbody></table></div>` : '<p class="subtle">No direct import Revision changes for this NamedGraph.</p>';
}

function clearBranchDiffRows() {
  for (const id of ['branchDiffTripleControls','branchDiffTripleTable','branchDiffPrevious','branchDiffNext','exportBranchDiffDetail']) el(id).hidden = true;
  el('branchDiffTriples').innerHTML = '';
  el('branchDiffTripleCounts').textContent = '';
}

async function openBranchDiffGraph(id) {
  if (!branchDiffView?.overview) return;
  const graph = branchDiffView.overview.graphs.find(graph => graph.id === id);
  if (!graph) return;
  branchDiffController?.abort();
  branchDiffController = null;
  branchDiffView.graph = graph;
  branchDiffView.offset = 0;
  branchDiffView.pages = [0];
  branchDiffView.page = 0;
  el('branchDiffFilter').value = '';
  el('branchDiffDetail').hidden = false;
  el('branchDiffGraphTitle').textContent = graph.iri;
  el('branchDiffGraphVersions').innerHTML = ['from','to'].map((key,index) => `<div>${index ? 'B' : 'A'}: <code class="hash-value" data-copy-value>${escapeHTML(graph[key] || 'Not present')}</code></div>`).join('');
  el('branchDiffPreviewA').disabled = !graph.from;
  el('branchDiffPreviewB').disabled = !graph.to;
  renderBranchDiffImports(graph);
  renderBranchDiffOverview();
  clearBranchDiffRows();
  el('branchDiffDetail').scrollIntoView?.({block:'nearest'});
  if (!graph.from || !graph.to || graph.from === graph.to) {
    branchDiffBusy(false);
    branchDiffError('');
    el('branchDiffTripleStatus').textContent = !graph.from ? 'NamedGraph added to the Dataset. Preview B to view its contents.' : !graph.to ? 'NamedGraph removed from the Dataset. Preview A to view its contents.' : 'NamedGraph SST content is identical. Import Revision changes are listed separately above.';
    return;
  }
  await loadBranchDiffTriples(0);
}

async function loadBranchDiffTriples(page) {
  const view = branchDiffView;
  clearBranchDiffRows();
  el('branchDiffTripleStatus').textContent = 'Reading both SST snapshots and computing changed Triples…';
  const query = branchDiffQuery('detail');
  query.set('offset',view.pages[page] || 0);
  query.set('filter',el('branchDiffFilter').value);
  await branchDiffRequest(query,'Reading snapshots / computing Diff (cancellable)…',data => {
    view.page = page;
    if (data.nextOffset) view.pages[page+1] = data.nextOffset;
    el('branchDiffTripleStatus').textContent = data.rows.length ? `Showing ${view.pages[page]+1}–${view.pages[page]+data.rows.length} of ${data.total} filtered changed Triples.` : 'No changed Triples in this filter. Import Revision changes are listed separately above.';
    el('branchDiffTripleCounts').textContent = `${data.added} added · ${data.removed} removed`;
    renderBranchDiffTriples(data);
    el('branchDiffTripleControls').hidden = false;
    el('branchDiffTripleTable').hidden = !data.rows.length;
    el('branchDiffPrevious').hidden = page === 0;
    el('branchDiffNext').hidden = !data.nextOffset;
    const download = branchDiffQuery('detail');
    download.set('download','1');
    el('exportBranchDiffDetail').href = `/api/branch-diff?${download}`;
    el('exportBranchDiffDetail').hidden = false;
  });
  if (!branchDiffView || view !== branchDiffView) return;
  if (el('branchDiffError').textContent) el('branchDiffTripleStatus').textContent = 'Diff is unavailable or incomplete. No complete Triple result is shown.';
}

function renderBranchDiffTriples(data) {
  const subjects = new Map();
  for (const row of data.rows) {
    if (!subjects.has(row.subject)) subjects.set(row.subject,{status:row.subjectStatus || '',properties:new Map()});
    const properties = subjects.get(row.subject).properties;
    if (!properties.has(row.predicate)) properties.set(row.predicate,[]);
    properties.get(row.predicate).push(row);
  }
  const valueHTML = (row,hideMarker) => {
    const added = row.flag > 0;
    return `<span class="diff-value ${added ? 'added' : 'removed'}" aria-label="${added ? 'Added' : 'Removed'} value">${hideMarker ? '' : `<span class="diff-marker" aria-hidden="true">${added ? '+' : '−'}</span>`}<code data-copy-value>${escapeHTML(row.object)}</code></span>`;
  };
  const groups = [...subjects];
  el('branchDiffTriples').innerHTML = groups.map(([subject,group],index) => {
    const wholeSubject = group.status === 'added' || group.status === 'removed';
    const badge = wholeSubject ? `<span class="diff-subject-status ${group.status}">${group.status === 'added' ? '+ Added' : '− Removed'}</span>` : '';
    const properties = [...group.properties].map(([predicate,rows]) => {
      const removed = rows.filter(row => row.flag < 0);
      const added = rows.filter(row => row.flag > 0);
      const paired = !wholeSubject && rows.length === 2 && removed.length === 1 && added.length === 1 && rows.every(row => row.pairable);
      const values = paired ? `${valueHTML(removed[0],true)}<span class="diff-arrow" aria-hidden="true">→</span>${valueHTML(added[0],true)}`
        : [...removed,...added].map(row => valueHTML(row,wholeSubject)).join('');
      return `<div class="diff-property"><code class="diff-predicate" data-copy-value>${escapeHTML(predicate)}</code><div class="diff-values${paired ? ' paired' : ''}">${values}</div></div>`;
    }).join('');
    const before = index === 0 && data.continuedBefore ? '<span class="subtle">Continued from previous page</span>' : '';
    const after = index === groups.length-1 && data.continuedAfter ? '<p class="diff-continuation">This Subject continues on the next page.</p>' : '';
    return `<section class="diff-subject${wholeSubject ? ' diff-subject-'+group.status : ''}"><div class="diff-subject-header"><code data-copy-value>${escapeHTML(subject)}</code>${badge}${before}</div>${properties}${after}</section>`;
  }).join('');
}

// Convert the existing Base58 display Hash using the exact-key endpoint rather
// than maintaining a second Base58 implementation in the browser.
async function previewBranchDiffSide(side) {
  const view = branchDiffView;
  const hash = view?.graph?.[side];
  if (!hash) return;
  const query = new URLSearchParams({source:view.source,tx:view.tx,path:'bmdy',focusText:hash,focusFormat:'hash'});
  await branchDiffRequestPreview(query,view);
}

async function branchDiffRequestPreview(query,view) {
  branchDiffController?.abort();
  const controller = branchDiffController = new AbortController();
  const timer = setTimeout(() => controller.abort(),20000);
  branchDiffBusy(true,'Opening NamedGraph preview…');
  branchDiffError('');
  try {
    const data = await fetchInspection(`/api/bucket?${query}`,controller);
    if (controller !== branchDiffController || view !== branchDiffView || view.source !== state.inspectionSource) return;
    if (data.transactionId !== view.tx || data.entries.length !== 1) throw new Error('Repository changed; reload the Dataset and compare again.');
    await openInspectionValue([{raw:'bmdy',display:'ngr'}],data.entries[0],view.tx,view.source);
  } catch(error) {
    if (controller === branchDiffController && view === branchDiffView) branchDiffError(error.message);
  } finally {
    clearTimeout(timer);
    if (controller === branchDiffController && view === branchDiffView) { branchDiffController = null; branchDiffBusy(false); }
  }
}

el('openBranchDiff').onclick = openBranchDiff;
el('reloadBranchDiff').onclick = async () => {
  const path = state.path.map(part => ({...part}));
  const source = state.inspectionSource;
  await openBucket(path);
  if (source === state.inspectionSource && JSON.stringify(path) === JSON.stringify(state.path)) await openBranchDiff();
};
el('closeBranchDiff').onclick = () => { resetBranchDiff(); syncBranchDiff(); };
el('branchDiffForm').onsubmit = compareDatasetBranches;
el('swapBranchDiff').onclick = () => {
  const from = el('branchDiffFrom').value;
  el('branchDiffFrom').value = el('branchDiffTo').value;
  el('branchDiffTo').value = from;
  clearBranchDiffComparison();
};
function clearBranchDiffComparison() {
  if (!branchDiffView) return;
  clearTimeout(branchDiffView.rowTimer);
  branchDiffController?.abort();
  branchDiffController = null;
  branchDiffView.overview = null;
  branchDiffView.graph = null;
  el('branchDiffOverview').hidden = true;
  el('branchDiffDetail').hidden = true;
  branchDiffError('');
  branchDiffBusy(false);
}
el('branchDiffFrom').onchange = clearBranchDiffComparison;
el('branchDiffTo').onchange = clearBranchDiffComparison;
el('cancelBranchDiff').onclick = () => {
  branchDiffController?.abort();
  branchDiffController = null;
  branchDiffBusy(false,'Cancelled.');
  branchDiffError('Comparison cancelled. Retry to obtain a complete result.');
  el('branchDiffTripleStatus').textContent = 'Diff cancelled. No complete Triple result is shown.';
};
el('branchDiffUnchanged').onchange = () => { if (branchDiffView?.overview) renderBranchDiffOverview(); };
el('branchDiffGraphs').onclick = event => {
  if (event.detail > 1) { clearTimeout(branchDiffView?.rowTimer); return; }
  const row = event.target.closest('tr[data-graph]');
  if (!row || !branchDiffView) return;
  clearTimeout(branchDiffView.rowTimer);
  const view = branchDiffView;
  view.rowTimer = setTimeout(() => { if (view === branchDiffView) openBranchDiffGraph(row.dataset.graph); },250);
};
el('branchDiffGraphs').onkeydown = event => {
  const row = event.target.closest('tr[data-graph]');
  if (row && ['Enter',' '].includes(event.key)) { event.preventDefault(); openBranchDiffGraph(row.dataset.graph); }
};
el('branchDiffPanel').ondblclick = event => {
  clearTimeout(branchDiffView?.rowTimer);
  const value = event.target.closest('[data-copy-value]');
  if (!value) return;
  event.preventDefault();
  const range = document.createRange(); range.selectNodeContents(value);
  const selection = window.getSelection(); selection.removeAllRanges(); selection.addRange(range);
};
el('branchDiffFilter').onchange = () => { if (branchDiffView?.graph) { branchDiffView.pages = [0]; loadBranchDiffTriples(0); } };
el('branchDiffPrevious').onclick = () => loadBranchDiffTriples(branchDiffView.page-1);
el('branchDiffNext').onclick = () => loadBranchDiffTriples(branchDiffView.page+1);
el('branchDiffPreviewA').onclick = () => previewBranchDiffSide('from');
el('branchDiffPreviewB').onclick = () => previewBranchDiffSide('to');
el('exportBranchDiffOverview').onclick = () => { if (branchDiffView?.overview) downloadInspectionJSON('dataset-branch-overview.json',branchDiffView.overview); };
