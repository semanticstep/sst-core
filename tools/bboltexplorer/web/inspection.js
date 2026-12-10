// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

let inspectionHashSearch = null;
let inspectionValueController = null;
let inspectionKeyController = null;
let revisionIdentityController = null;
const revisionIdentityCache = new Map();
let datasetDetailsController = null;
const datasetIdentityCache = new Map();
const datasetCommitCache = new Map();

function abortDatasetDetails() {
  datasetDetailsController?.abort();
  datasetDetailsController = null;
}

async function resolveDatasetDetails(entries, path, transactionId, source, readID) {
  if (state.mode !== 'remote' || path[0]?.display !== 'ds' || path.length > 2) return;
  const cacheKey = key => JSON.stringify([source, transactionId, key]);
  const remember = (cache, key, value) => {
    if (cache.size >= 512) cache.delete(cache.keys().next().value);
    cache.set(key, value);
  };
  if (path.length === 1) {
    for (const entry of entries) if (entry.summary?.dataset_iri) remember(datasetIdentityCache, cacheKey(entry.raw), entry.summary.dataset_iri);
    return;
  }
  abortDatasetDetails();
  const controller = datasetDetailsController = new AbortController();
  const activePage = () => datasetDetailsController === controller && state.bucketReadID === readID && state.inspectionSource === source;
  const current = () => activePage() && !controller.signal.aborted;
  const timeout = setTimeout(() => controller.abort(), 20000);
  const reads = new Map();
  const read = (bucket, key) => {
    const requestKey = JSON.stringify([bucket, key]);
    if (!reads.has(requestKey)) {
      const query = inspectionParameters([{raw:bucket,display:bucket}], source, transactionId);
      query.set('focus', key);
      reads.set(requestKey, fetchInspection(`/api/bucket?${query}`, controller).then(page => {
        if (page.transactionId !== transactionId) throw new Error('Repository changed; reload the page.');
        return page.entries[0]?.summary;
      }));
    }
    return reads.get(requestKey);
  };
  const jobs = [];
  if (!state.datasetIRI) jobs.push(async () => {
    const key = cacheKey(path[1].raw);
    try {
      const iri = datasetIdentityCache.get(key) || (await read('ZHM', path[1].raw))?.dataset_iri;
      if (iri && current()) {
        remember(datasetIdentityCache, key, iri);
        state.datasetIRI = iri;
        el('datasetIRIValue').textContent = iri;
      }
    } catch (error) { if (current()) el('datasetIRIValue').title = error.message; }
  });
  for (const entry of entries.filter(entry => entry.summary?.detailsPending && entry.summary?.referenced_commit)) jobs.push(async () => {
    const node = field => el('entries').querySelector(`[data-dataset-record="${entry.raw}"][data-field="${field}"]`);
    const key = cacheKey(entry.summary.referencedCommit);
    const message = node('message');
    if (message) message.textContent = 'Loading Commit details…';
    try {
      const raw = entry.summary.referenced_commit.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
      const summary = datasetCommitCache.get(key) || await read('Yw', raw);
      if (!current()) return;
      if (!summary) throw new Error('Commit summaries are unavailable on this server.');
      remember(datasetCommitCache, key, summary);
      Object.assign(entry.summary, {message:summary.message || '',author:summary.author || '',timestamp:summary.timestamp || '',detailsPending:false});
      for (const field of ['message','author','timestamp']) {
        const target = node(field);
        const value = summary[field] || '';
        const date = field === 'timestamp' && value ? new Date(value) : null;
        if (target) {
          target.textContent = date && !Number.isNaN(date.getTime()) ? date.toLocaleString('sv-SE', {timeZoneName:'shortOffset'}) : value || '—';
          target.title = value;
        }
      }
    } catch (error) { if (current() && message) { message.textContent = 'Commit details unavailable'; message.title = error.message; } }
  });
  let position = 0;
  const worker = async () => { while (current() && position < jobs.length) await jobs[position++](); };
  try { await Promise.all(Array.from({length:Math.min(4, jobs.length)}, worker)); }
  finally {
    clearTimeout(timeout);
    if (activePage() && controller.signal.aborted) for (const entry of entries) {
      const node = el('entries').querySelector(`[data-dataset-record="${entry.raw}"][data-field="message"]`);
      if (node?.textContent === 'Loading Commit details…') { node.textContent = 'Commit details unavailable'; node.title = 'Lookup timed out. Reload the page to retry.'; }
    }
  }
}

function abortRevisionIdentities() {
  revisionIdentityController?.abort();
  revisionIdentityController = null;
}

// Older inspection servers omit Dataset IRI. Resolve only the displayed page,
// using bounded SST header previews, without holding up the Bucket response.
async function resolveRevisionIdentities(entries, path, transactionId, source, readID) {
  if (state.mode !== 'remote' || path[0]?.display !== 'dsr' || path.length > 2) return;
  abortRevisionIdentities();
  const controller = revisionIdentityController = new AbortController();
  const activePage = () => revisionIdentityController === controller && state.bucketReadID === readID && state.inspectionSource === source;
  const current = () => activePage() && !controller.signal.aborted;
  const keyEncoding = value => (value || '').replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const incompleteIRI = summary => !summary?.dataset_iri || summary.truncated && new TextEncoder().encode(summary.dataset_iri).length >= 1024;
  const jobs = path.length === 1
    ? entries.filter(entry => entry.kind === 'bucket' && incompleteIRI(entry.summary) && !entry.resolvedDatasetIRI).map(entry => ({entry, key:entry.raw, graph:keyEncoding(entry.summary?.default_named_graph_revision)}))
    : state.datasetIRI ? [] : [{key:path[1].raw, graph:keyEncoding(entries.find(entry => entry.raw === 'AA')?.rawValue)}];
  const timeout = setTimeout(() => controller.abort(), 20000);
  const inFlight = new Map();
  const graphs = new Map();
  const read = async (bucketPath, focus) => {
    const query = inspectionParameters(bucketPath, source, transactionId);
    query.set('focus', focus);
    const page = await fetchInspection(`/api/bucket?${query}`, controller);
    if (page.transactionId !== transactionId) throw new Error('Repository changed; reload the page.');
    return page;
  };
  const identity = job => {
    const cacheKey = JSON.stringify([source, transactionId, job.key]);
    if (revisionIdentityCache.has(cacheKey)) return Promise.resolve(revisionIdentityCache.get(cacheKey));
    if (inFlight.has(cacheKey)) return inFlight.get(cacheKey);
    const pending = (async () => {
      let graph = job.graph;
      if (!graph) {
        const revision = await read([{raw:'ZHNy',display:'dsr'},{raw:job.key,display:job.key}], 'AA');
        if (revision.datasetIRI) return revision.datasetIRI;
        graph = keyEncoding(revision.entries.find(entry => entry.raw === 'AA')?.rawValue);
      }
      if (!graph) return '';
      if (!graphs.has(graph)) graphs.set(graph, read([{raw:'bmdy',display:'ngr'}], graph));
      const graphPage = await graphs.get(graph);
      return graphPage.entries[0]?.namedGraphIRI || '';
    })().then(iri => {
      if (iri && current()) {
        if (revisionIdentityCache.size >= 512) revisionIdentityCache.delete(revisionIdentityCache.keys().next().value);
        revisionIdentityCache.set(cacheKey, iri);
      }
      return iri;
    });
    inFlight.set(cacheKey, pending);
    return pending;
  };
  let position = 0;
  const worker = async () => {
    while (current() && position < jobs.length) {
      const job = jobs[position++];
      const node = path.length === 1 ? el('entries').querySelector(`[data-revision="${job.key}"]`) : el('datasetIRIValue');
      if (node) node.textContent = 'Loading…';
      try {
        const iri = await identity(job);
        if (!current()) return;
        if (job.entry) job.entry.resolvedDatasetIRI = iri;
        else state.datasetIRI = iri;
        if (node) { node.textContent = iri || 'Unavailable'; node.title = iri || 'The default NamedGraph IRI is unavailable.'; }
      } catch (error) {
        if (!current()) return;
        if (node) { node.textContent = 'Unavailable'; node.title = error.message; }
      }
    }
  };
  try { await Promise.all(Array.from({length:Math.min(4, jobs.length)}, worker)); }
  finally {
    clearTimeout(timeout);
    if (activePage() && controller.signal.aborted) for (const job of jobs) {
      const node = path.length === 1 ? el('entries').querySelector(`[data-revision="${job.key}"]`) : el('datasetIRIValue');
      if (node?.textContent === 'Loading…') {
        node.textContent = 'Unavailable';
        node.title = 'Identity lookup timed out. Reload the page to retry.';
      }
    }
  }
}

function inspectionParameters(path, source, transactionId = '') {
  const query = new URLSearchParams({source});
  path.forEach(part => query.append('path', part.raw));
  if (transactionId) query.set('tx', transactionId);
  return query;
}

async function fetchInspection(url, controller) {
  const timeout = setTimeout(() => controller.abort(), 20000);
  try {
    const response = await fetch(url, {signal:controller.signal});
    const data = await response.json();
    if (!response.ok) {
      const error = new Error(data.error || response.statusText);
      error.status = response.status;
      throw error;
    }
    return data;
  } catch (error) {
    if (error.name === 'AbortError') throw new Error('Inspection interrupted or timed out. Retry the read when the server is available.');
    throw error;
  } finally {
    clearTimeout(timeout);
  }
}

function updateInspectionTransaction() {
  el('inspectionTransaction').textContent = state.transactionId ? `Read transaction ${state.transactionId}. Value previews and JSON page exports include up to 4096 raw bytes per entry. Use Read value to download a complete value.` : '';
}

function resetInspection() {
  if (typeof resetBranchDiff === 'function') resetBranchDiff();
  if (typeof closeInspectionValue === 'function') closeInspectionValue();
  abortRevisionIdentities();
  abortDatasetDetails();
  clearTimeout(state.rowNavigationTimer);
  state.bucketController?.abort();
  state.bucketController = null;
  el('bucketInspector').ariaBusy = 'false';
  el('bucketStatus').textContent = '';
  inspectionHashSearch?.controller?.abort();
  inspectionValueController?.abort();
  inspectionKeyController?.abort();
  inspectionHashSearch = null;
  inspectionValueController = null;
  inspectionKeyController = null;
  el('inspectionError').innerHTML = '';
  el('inspectionHashResults').innerHTML = '';
  el('inspectionHashStatus').textContent = '';
  el('inspectionValuePanel').hidden = true;
  el('continueInspectionHash').disabled = true;
  el('findInspectionHash').disabled = false;
  el('exportInspectionHash').disabled = true;
  updateInspectionTransaction();
}

async function lookupInspectionKey(event) {
  event.preventDefault();
  if (typeof resetBranchDiff === 'function') resetBranchDiff();
  if (typeof closeInspectionValue === 'function') closeInspectionValue();
  abortRevisionIdentities();
  abortDatasetDetails();
  clearTimeout(state.rowNavigationTimer);
  state.bucketController?.abort();
  state.bucketController = null;
  el('bucketInspector').ariaBusy = 'false';
  el('bucketStatus').textContent = '';
  inspectionKeyController?.abort();
  const controller = new AbortController();
  inspectionKeyController = controller;
  const source = state.inspectionSource;
  const path = state.path.map(part => ({...part}));
  const readID = state.bucketReadID = (state.bucketReadID || 0) + 1;
  const query = inspectionParameters(path, source);
  query.set('focusText', el('inspectionKey').value);
  query.set('focusFormat', el('inspectionKeyFormat').value);
  el('inspectionError').innerHTML = '';
  el('bucketInspector').ariaBusy = 'true';
  el('bucketStatus').textContent = 'Finding exact key…';
  try {
    if (!el('inspectionKey').value) throw new Error('Enter an exact key.');
    const page = await fetchInspection(`/api/bucket?${query}`, controller);
    if (controller !== inspectionKeyController || state.bucketReadID !== readID || state.inspectionSource !== source || JSON.stringify(state.path) !== JSON.stringify(path)) return;
    state.transactionId = page.transactionId;
    state.summaryNotice = page.summaryNotice || '';
    state.datasetIRI = page.datasetIRI || '';
    state.page = 0;
    state.pageCursors = [''];
    state.next = '';
    renderRows(page.entries);
    updatePager();
    resolveRevisionIdentities(page.entries, path, page.transactionId, source, readID);
    resolveDatasetDetails(page.entries, path, page.transactionId, source, readID);
  } catch (error) {
    if (controller === inspectionKeyController && state.bucketReadID === readID) el('inspectionError').innerHTML = `<div class="error">${escapeHTML(error.message)}</div>`;
  } finally {
    if (controller === inspectionKeyController && state.bucketReadID === readID) {
      el('bucketInspector').ariaBusy = 'false';
      el('bucketStatus').textContent = '';
    }
  }
}

async function showInspectionValue(path, entry, transactionId = state.transactionId, source = state.inspectionSource) {
  return openInspectionValue(path, entry, transactionId, source);
}

async function findInspectionHash(event) {
  event.preventDefault();
  inspectionHashSearch?.controller?.abort();
  const path = el('inspectionHashScope').value === 'current' ? state.path.map(part => ({...part})) : [];
  if (el('inspectionHashScope').value === 'current' && !path.length) {
    el('inspectionError').innerHTML = '<div class="error">Open a Bucket before searching the current Bucket.</div>';
    return;
  }
  inspectionHashSearch = {
    source: state.inspectionSource, hash: el('inspectionHash').value.trim(), path,
    cursor: '', transactionId: '', matches: [], scanned: 0, busy: false, stale: false
  };
  el('inspectionHashResults').innerHTML = '';
  await continueInspectionHash();
}

async function continueInspectionHash() {
  const search = inspectionHashSearch;
  if (!search || search.busy || search.stale) return;
  search.busy = true;
  search.controller = new AbortController();
  el('findInspectionHash').disabled = true;
  el('continueInspectionHash').disabled = true;
  el('exportInspectionHash').disabled = true;
  el('inspectionError').innerHTML = '';
  el('inspectionHashStatus').textContent = 'Scanning a page of stored values…';
  const query = inspectionParameters(search.path, search.source, search.transactionId);
  query.set('hash', search.hash);
  if (search.cursor) query.set('cursor', search.cursor);
  try {
    const result = await fetchInspection(`/api/references?${query}`, search.controller);
    if (search !== inspectionHashSearch) return;
    search.matches.push(...result.matches);
    search.scanned += result.scannedEntries;
    search.cursor = result.nextCursor || '';
    search.transactionId = result.transactionId;
    el('inspectionHashStatus').textContent = `${search.matches.length} matching records; ${search.scanned} value entries scanned; transaction ${search.transactionId}. ${search.cursor ? 'Continue scan to inspect more records.' : 'Scan complete.'}`;
    el('inspectionHashResults').innerHTML = search.matches.map((match, index) => `<div><button data-match="${index}" type="button">Open record</button> <code>${escapeHTML(match.path.map(part => part.display).join(' / '))} / ${escapeHTML(match.entry.key)}</code><div class="subtle">${escapeHTML(match.entry.interpretation)}</div></div>`).join('');
    el('inspectionHashResults').querySelectorAll('button').forEach(button => {
      button.onclick = () => {
        const match = search.matches[Number(button.dataset.match)];
        openBucket(match.path, 0, match.entry.raw, search.transactionId);
      };
    });
  } catch (error) {
    if (search !== inspectionHashSearch) return;
    search.stale = error.status === 409;
    el('inspectionHashStatus').textContent = `Scan stopped after ${search.scanned} entries. Start a new search if the Repository changed.`;
    el('inspectionError').innerHTML = `<div class="error">${escapeHTML(error.message)}</div>`;
  } finally {
    if (search === inspectionHashSearch) {
      search.busy = false;
      el('findInspectionHash').disabled = false;
      el('continueInspectionHash').disabled = !search.cursor || search.stale;
      el('exportInspectionHash').disabled = !search.transactionId;
    }
  }
}

function downloadInspectionJSON(filename, data) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], {type:'application/json'}));
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function updateInspectionKeyHint() {
  const formats = {
    hash: {
      example: '5KNPaqqoPE3dTyojRULbCExMF82cDuCzDDogU1HjCg9n',
      hint: 'Enter the complete 44-character SST Base58 Hash. Lookup decodes it to a 32-byte key. Commit and DatasetRevision Hashes identify sub-Buckets under c and dsr. NamedGraphRevision Hashes identify values under ngr.'
    },
    uuid: {
      example: 'a31863cc-2702-5241-b4c5-6da20b4a95a2',
      hint: 'UUID accepts xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx, urn:uuid:..., {UUID}, or 32 hex digits. Lookup decodes it to a 16-byte key. For a Dataset UUID, open ds first.'
    },
    hex: {
      example: '00ff10 or 0x00ff10',
      hint: 'Enter two hexadecimal digits per byte, with an optional 0x prefix. Uppercase and lowercase digits are accepted. Use an even number of digits without spaces or separators. Example 00ff10 represents bytes 00 FF 10.'
    },
    base64: {
      example: 'AP8Q',
      hint: 'Enter standard Base64 encoding of the key bytes, using + and / with = padding when required. Example AP8Q represents bytes 00 FF 10. Use the Base64 format for encoded bytes, including binary key prefixes.'
    },
    text: {
      example: 'message',
      hint: 'Enter the exact key as UTF-8 text, without surrounding quotes. Case and spaces are preserved. Example message looks up the key named message. Escape sequences such as \\x00 are treated as literal text.'
    }
  };
  const format = formats[el('inspectionKeyFormat').value] || formats.hash;
  el('inspectionKey').placeholder = format.example;
  el('inspectionKeyHint').textContent = `Exact lookup searches only the current Bucket. ${format.hint}`;
}

el('inspectionKeyFormat').onchange = updateInspectionKeyHint;
updateInspectionKeyHint();
el('inspectionKeyForm').onsubmit = lookupInspectionKey;
el('inspectionHashForm').onsubmit = findInspectionHash;
el('continueInspectionHash').onclick = continueInspectionHash;
el('exportInspectionHash').onclick = () => {
  if (!inspectionHashSearch?.transactionId) return;
  const {source, hash, path, transactionId, scanned, cursor, matches, stale} = inspectionHashSearch;
  downloadInspectionJSON('sst-hash-matches.json', {source, hash, path, transactionId, scannedEntries:scanned, complete:!cursor && !stale, stale, valueEncoding:'base64', previewBytes:4096, matches});
};
el('exportBucketPage').onclick = () => downloadInspectionJSON('sst-bucket-page.json', {
  source:state.inspectionPageSource, path:state.inspectionPath || [], transactionId:state.inspectionPageTransaction,
  valueEncoding:'base64', previewBytes:4096, entries:state.inspectionEntries || []
});
