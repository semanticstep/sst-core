// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

let inspectionValueView = null;
let inspectionTurtleController = null;

function cancelInspectionTurtle(showStatus = true) {
  inspectionTurtleController?.abort();
  inspectionTurtleController = null;
  el('inspectionTTLStatus').ariaBusy = 'false';
  el('cancelInspectionTTL').disabled = true;
  if (showStatus && inspectionValueView) {
    el('inspectionTTLStatus').textContent = 'Cancelled. The SST download is still available.';
    el('retryInspectionTTL').hidden = false;
  }
  el('downloadInspectionTTL').disabled = !inspectionValueView?.turtle;
}

function closeInspectionValue() {
  inspectionValueController?.abort();
  inspectionValueController = null;
  cancelInspectionTurtle(false);
  inspectionValueView = null;
  el('inspectionValuePanel').hidden = true;
}

function inspectionValueQuery(view) {
  const query = inspectionParameters(view.path, view.source, view.transactionId);
  query.set('key', view.entry.raw);
  return query;
}

function updateValueDownload(view) {
  const query = inspectionValueQuery(view);
  query.set('download', '1');
  el('downloadInspectionValue').href = `/api/value?${query}`;
}

async function openInspectionValue(path, entry, transactionId, source) {
  closeInspectionValue();
  const view = inspectionValueView = {path:path.map(part => ({...part})), entry, transactionId, source, graph:path.length === 1 && path[0].display === 'ngr', raw:false, turtle:null};
  el('inspectionError').innerHTML = '';
  el('inspectionValueTitle').textContent = view.graph ? 'NamedGraph preview' : 'Raw value';
  el('inspectionValueLocation').textContent = `${source} / ${path.map(part => part.display).join(' / ')} / ${entry.fullHash || entry.key}`;
  el('inspectionValueSize').textContent = entry.valueSize ? `${formatBytes(entry.valueSize)} SST binary` : '';
  el('inspectionValueTabs').hidden = !view.graph;
  el('downloadInspectionValue').textContent = view.graph ? 'Download As SST' : 'Download full raw value';
  el('inspectionRawPanel').setAttribute?.('role', view.graph ? 'tabpanel' : 'region');
  el('inspectionRawPanel').setAttribute?.('aria-labelledby', view.graph ? 'inspectionRawTab' : 'inspectionValueTitle');
  el('downloadInspectionTTL').hidden = !view.graph;
  el('downloadInspectionTTL').disabled = true;
  el('cancelInspectionTTL').hidden = !view.graph;
  el('inspectionTTLText').textContent = '';
  el('inspectionTTLNotice').textContent = '';
  el('inspectionValueHex').textContent = '';
  el('inspectionValueText').textContent = '';
  el('inspectionValuePanel').hidden = false;
  el('inspectionValuePanel').scrollIntoView?.({block:'start'});
  updateValueDownload(view);
  return view.graph ? selectInspectionTurtle() : selectInspectionRaw();
}

async function selectInspectionRaw() {
  const view = inspectionValueView;
  if (!view) return;
  cancelInspectionTurtle(false);
  el('inspectionTurtlePanel').hidden = true;
  el('inspectionRawPanel').hidden = false;
  selectInspectionValueTab('inspectionRawTab');
  if (view.raw) return;
  inspectionValueController?.abort();
  const controller = inspectionValueController = new AbortController();
  try {
    const value = await fetchInspection(`/api/value?${inspectionValueQuery(view)}`, controller);
    if (controller !== inspectionValueController || view !== inspectionValueView || state.inspectionSource !== view.source) return;
    const bytes = Uint8Array.from(atob(value.data), char => char.charCodeAt(0));
    view.transactionId = value.transactionId;
    view.raw = true;
    el('inspectionValueSize').textContent = `${formatBytes(value.totalSize)} total; ${formatBytes(bytes.length)} shown; read transaction ${value.transactionId}.`;
    el('inspectionValueHex').textContent = [...bytes].map(byte => byte.toString(16).padStart(2, '0')).join(' ');
    el('inspectionValueText').textContent = new TextDecoder().decode(bytes);
    updateValueDownload(view);
  } catch (error) {
    if (controller === inspectionValueController && view === inspectionValueView) el('inspectionError').innerHTML = `<div class="error">${escapeHTML(error.message)}</div>`;
  }
}

function showTurtleResult(view, result) {
  view.turtle = result;
  view.transactionId = result.transactionId;
  el('inspectionTTLText').textContent = result.text;
  el('inspectionTTLStatus').textContent = result.cached ? 'Turtle preview ready (cached).' : 'Turtle preview ready.';
  el('inspectionTTLNotice').textContent = result.truncated
    ? 'Preview fragment: limited to 2000 lines or 1 MiB. Download full .ttl for the complete Turtle file.'
    : 'Complete Turtle export of this NamedGraph. Imported graph contents are not expanded.';
  el('inspectionValueLocation').textContent = `${result.iri} · ${view.entry.fullHash || view.entry.key}`;
  updateValueDownload(view);
}

async function readTurtleEvents(response, receive) {
  if (!response.ok) { const data = await response.json(); throw new Error(data.error || response.statusText); }
  let complete = false;
  const event = line => {
    if (!line.trim()) return;
    const item = JSON.parse(line);
    if (item.phase === 'error') { const error = new Error(item.error); error.status = item.status; throw error; }
    if (item.phase === 'complete') complete = true;
    receive(item);
  };
  if (response.body?.getReader) {
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let pending = '';
    try {
      for (;;) {
        const {value, done} = await reader.read();
        pending += decoder.decode(value, {stream:!done});
        if (pending.length > 8 * 1024 * 1024) throw new Error('Turtle preview response exceeds its size limit.');
        let newline;
        while ((newline = pending.indexOf('\n')) >= 0) { event(pending.slice(0,newline)); pending = pending.slice(newline+1); }
        if (done) break;
      }
      if (pending) event(pending);
    } finally { reader.releaseLock(); }
  } else { (await response.text()).split('\n').forEach(event); }
  if (!complete) throw new Error('Turtle preview was interrupted. Retry the read.');
}

async function selectInspectionTurtle(download = false) {
  const view = inspectionValueView;
  if (!view?.graph) return;
  inspectionValueController?.abort();
  inspectionValueController = null;
  el('inspectionTurtlePanel').hidden = false;
  el('inspectionRawPanel').hidden = true;
  selectInspectionValueTab('inspectionTurtleTab');
  if (!download && view.turtle) { showTurtleResult(view, view.turtle); return; }
  cancelInspectionTurtle(false);
  inspectionValueController?.abort();
  const controller = inspectionTurtleController = new AbortController();
  const current = () => controller === inspectionTurtleController && view === inspectionValueView && state.inspectionSource === view.source;
  el('inspectionTTLStatus').ariaBusy = 'true';
  el('inspectionTTLStatus').textContent = download ? 'Preparing full Turtle download…' : 'Loading Turtle preview…';
  el('cancelInspectionTTL').disabled = false;
  el('downloadInspectionTTL').disabled = true;
  el('retryInspectionTTL').hidden = true;
  const timeout = setTimeout(() => controller.abort(), 100000);
  try {
    const query = inspectionValueQuery(view);
    if (download) query.set('download', '1');
    const response = await fetch(`/api/ttl?${query}`, {signal:controller.signal});
    if (!current()) return;
    if (download) {
      if (!response.ok) { const data = await response.json(); throw new Error(data.error || response.statusText); }
      if (!response.headers.get('Content-Type')?.startsWith('text/turtle')) throw new Error('Invalid Turtle download response.');
      const blob = await response.blob();
      if (!current()) return;
      saveInspectionBlob(view.turtle.filename, blob);
      el('inspectionTTLStatus').textContent = 'Complete Turtle file downloaded.';
    } else {
      await readTurtleEvents(response, item => {
        if (!current()) return;
        if (item.phase === 'waiting') el('inspectionTTLStatus').textContent = 'Waiting for the conversion worker…';
        if (item.phase === 'reading') el('inspectionTTLStatus').textContent = `Reading SST: ${formatBytes(item.received)} / ${formatBytes(item.total)}…`;
        if (item.phase === 'converting') el('inspectionTTLStatus').textContent = 'Converting SST to Turtle…';
        if (item.phase === 'complete') showTurtleResult(view, item);
      });
    }
  } catch (error) {
    if (current()) {
      el('inspectionTTLStatus').textContent = controller.signal.aborted ? 'Conversion interrupted or timed out. Retry the read.' : error.message;
      el('retryInspectionTTL').hidden = false;
    }
  } finally {
    clearTimeout(timeout);
    if (current()) {
      el('inspectionTTLStatus').ariaBusy = 'false';
      el('cancelInspectionTTL').disabled = true;
      el('downloadInspectionTTL').disabled = !view.turtle;
      inspectionTurtleController = null;
    }
  }
}

function saveInspectionBlob(filename, blob) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url; link.download = filename; link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function selectInspectionValueTab(selected) {
  for (const id of ['inspectionTurtleTab', 'inspectionRawTab']) {
    el(id).setAttribute?.('aria-selected', String(id === selected));
    el(id).tabIndex = id === selected ? 0 : -1;
  }
}

for (const id of ['inspectionTurtleTab', 'inspectionRawTab']) {
  el(id).onkeydown = event => {
    if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
    event.preventDefault();
    const target = event.key === 'Home' ? 'inspectionTurtleTab' : event.key === 'End' ? 'inspectionRawTab'
      : id === 'inspectionTurtleTab' ? 'inspectionRawTab' : 'inspectionTurtleTab';
    el(target).focus();
    el(target).click();
  };
}

el('closeInspectionValue').onclick = closeInspectionValue;
el('cancelInspectionTTL').onclick = () => cancelInspectionTurtle();
el('inspectionTurtleTab').onclick = () => selectInspectionTurtle();
el('inspectionRawTab').onclick = selectInspectionRaw;
el('retryInspectionTTL').onclick = () => selectInspectionTurtle();
el('downloadInspectionTTL').onclick = () => selectInspectionTurtle(true);
