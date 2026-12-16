import { state, actions } from '../store.js';
import { api } from '../api.js';
import { t } from '../i18n.js';
import { fmtBytes, fmtDate, fmtRelative, truncate, isJSON, prettyJSON, debounce, displayName } from '../utils.js';

const { computed, ref, watch, onMounted } = window.Vue;

function headerRows(obj) {
  const out = [];
  for (const [name, value] of Object.entries(obj || {})) {
    const vals = Array.isArray(value) ? value : [value];
    for (const v of vals) out.push([name, String(v ?? '')]);
  }
  return out;
}

// splitSSEBlocks 按空行切分事件块，与后端 nextSSEBlock 的边界一致。
function splitSSEBlocks(text) {
  const blocks = [];
  let cur = [];
  for (const line of String(text || '').split('\n')) {
    if (line.replace(/\r$/, '') === '') {
      if (cur.length) { blocks.push(cur.join('\n')); cur = []; }
      continue;
    }
    cur.push(line);
  }
  if (cur.length) blocks.push(cur.join('\n'));
  return blocks;
}

function bufferToBase64(buf) {
  const bytes = new Uint8Array(buf);
  let bin = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

// isSSEContent 检查 content_type 或响应头中的 Content-Type。
function isSSEObject(obj) {
  if (/text\/event-stream/i.test(obj?.content_type || '')) return true;
  const headers = obj?.resp_headers || {};
  const key = Object.keys(headers).find(k => k.toLowerCase() === 'content-type');
  return key ? /text\/event-stream/i.test(String([].concat(headers[key] || []).join(';'))) : false;
}

export default {
  name: 'CacheView',
  setup() {
    const search = ref(state.entriesQuery || '');
    const detail = ref(null);
    const detailLoading = ref(false);
    const detailError = ref('');
    const detailTab = ref('body');

    // 按 Key 批量清理
    const batchOpen = ref(false);
    const batchScope = ref('filter');
    const batchFilters = ref({ rule_id: '', q: '', method: '' });
    const batchKey = ref('');
    const batchMatch = ref('contains');
    const batchPreview = ref({ count: 0, bytes: 0 });
    const batchPreviewLoading = ref(false);
    const batchPreviewError = ref('');
    const batchDeleting = ref(false);

    // 版本（源本 + 副本）
    const versions = ref(null);
    const variantDetail = ref(null);
    const variantLoading = ref(false);
    const selID = ref('original');
    const renamingID = ref('');
    const renameText = ref('');
    const creatingVariant = ref(false);

    // 按新命中变量创建副本
    const copyOpen = ref(false);
    const copyVars = ref([]);
    const copySaving = ref(false);
    const copyError = ref('');

    // 通用内容编辑
    const bodyEditing = ref(false);
    const bodySaving = ref(false);
    const editStatus = ref(200);
    const editContentType = ref('');
    const editBody = ref('');
    const filePicker = ref(null);

    // SSE 事件编辑
    const sseEditing = ref(false);
    const sseSaving = ref(false);
    const sseEvents = ref([]);
    let sseSeq = 0;

    // 拖拽排序（SSE 事件 / 版本）
    const dragState = ref(null);
    const dragOverIndex = ref(-1);

    const total = computed(() => state.entries?.total || 0);
    const items = computed(() => state.entries?.items || []);
    const page = computed(() => Math.floor(state.entriesOffset / state.entriesLimit) + 1);
    const pages = computed(() => Math.max(1, Math.ceil(total.value / state.entriesLimit)));
    const rangeStart = computed(() => total.value ? state.entriesOffset + 1 : 0);
    const rangeEnd = computed(() => Math.min(state.entriesOffset + items.value.length, total.value));
    const drawerOpen = computed(() => detailLoading.value || !!detail.value || !!detailError.value);
    const drawerTitle = computed(() => displayName(detail.value?.rule_name) || t('缓存详情'));
    const drawerSubtitle = computed(() => detail.value?.key_hash || t('正在读取…'));
    const filterRule = computed(() => state.rules.find(r => r.id === state.entriesRule));
    const rulesByGroup = computed(() => {
      const groups = [];
      const byID = new Map();
      for (const g of state.groups || []) {
        const row = { id: g.id, name: g.name, slug: g.slug, rules: [] };
        byID.set(g.id, row);
        groups.push(row);
      }
      const ungrouped = { id: '__none__', name: t('未分组'), slug: '', rules: [] };
      for (const r of state.rules || []) {
        const row = byID.get(r.group_id);
        if (row) row.rules.push(r);
        else ungrouped.rules.push(r);
      }
      const out = groups.filter(g => g.rules.length);
      if (ungrouped.rules.length) out.push(ungrouped);
      return out;
    });
    const detailVars = computed(() => Object.entries(detail.value?.vars || {}).map(([name, value]) => ({ name, value })));
    const varsJSON = computed(() => JSON.stringify(detail.value?.vars || {}, null, 2));
    const copyVarCount = computed(() => Object.keys(detail.value?.vars || {}).length);

    const allVersions = computed(() => {
      const list = [];
      if (versions.value?.original) list.push(versions.value.original);
      for (const v of versions.value?.items || []) list.push(v);
      return list.sort((a, b) => (b.priority - a.priority) ||
        (a.id === 'original' ? -1 : b.id === 'original' ? 1 : 0));
    });
    const versionCount = computed(() => Math.max(0, allVersions.value.length - 1));
    const activeVersionName = computed(() => {
      const id = versions.value?.active_id;
      if (!id || id === 'original') return t('源本');
      return (versions.value?.items || []).find(v => v.id === id)?.name || t('副本');
    });
    const storageBytes = computed(() =>
      allVersions.value.reduce((n, v) => n + Number(v.body_size || 0), 0));
    const batchHasFilter = computed(() => {
      if (batchScope.value !== 'filter') return !!batchKey.value.trim();
      const f = batchFilters.value;
      return !!(f.rule_id || f.q || f.method || batchKey.value.trim());
    });
    const batchScopeHint = computed(() => {
      if (batchScope.value === 'all') return t('忽略当前页面筛选，仅按下面的 Key 条件匹配全部规则。');
      const f = batchFilters.value;
      const parts = [];
      if (f.rule_id) parts.push(t('规则：{name}', { name: displayName(state.rules.find(r => r.id === f.rule_id)?.name) || f.rule_id }));
      if (f.method) parts.push(t('方法：{method}', { method: f.method }));
      if (f.q) parts.push(t('搜索：{q}', { q: f.q }));
      return parts.length ? parts.join(' · ') : t('当前没有规则 / 方法 / 搜索筛选，需要填写 Key 条件。');
    });
    const selMeta = computed(() => {
      const found = allVersions.value.find(v => v.id === selID.value);
      if (found) return found;
      if (detail.value) {
        return {
          id: 'original', name: t('源本'), status: detail.value.status, body_size: detail.value.body_size,
          content_type: detail.value.content_type, active: true,
        };
      }
      return {};
    });
    const view = computed(() => selID.value === 'original' ? detail.value : variantDetail.value);
    const viewContentType = computed(() => {
      const ct = view.value?.content_type;
      if (ct) return ct;
      const headers = view.value?.resp_headers || {};
      const key = Object.keys(headers).find(k => k.toLowerCase() === 'content-type');
      return key ? String([].concat(headers[key] || [])[0] || '') : '';
    });
    const viewBinary = computed(() => !!view.value?.body_binary);
    const viewTruncated = computed(() => !!view.value?.body_truncated);
    const isSSE = computed(() => isSSEObject(view.value));
    const canEditSSE = computed(() => isSSE.value && !viewTruncated.value && !viewBinary.value);
    const canEditBody = computed(() => !!view.value && !viewTruncated.value && !viewBinary.value && !isSSE.value);
    const respHeaders = computed(() => headerRows(view.value?.resp_headers));
    const reqHeaders = computed(() => headerRows(detail.value?.req_headers));
    const viewIsJSON = computed(() => !!view.value && isJSON(view.value.body, viewContentType.value));
    const viewBody = computed(() => {
      if (!view.value) return '';
      if (viewIsJSON.value) return prettyJSON(view.value.body);
      return view.value.body || '';
    });

    function resetSSEEvents() {
      const delays = view.value?.sse_delays || [];
      sseEvents.value = splitSSEBlocks(view.value?.body).map((text, i) => ({
        id: ++sseSeq, text, delay: Math.max(0, Number(delays[i] || 0)),
      }));
    }
    function startSSEEdit() {
      resetSSEEvents();
      bodyEditing.value = false;
      sseEditing.value = true;
    }
    function cancelSSEEdit() {
      sseEditing.value = false;
      resetSSEEvents();
    }
    function insertEvent(after) {
      sseEvents.value.splice(after, 0, { id: ++sseSeq, text: 'data: ', delay: 0 });
    }
    function appendEvent() {
      sseEvents.value.push({ id: ++sseSeq, text: 'data: ', delay: 0 });
    }
    function removeEvent(i) {
      sseEvents.value.splice(i, 1);
    }
    function moveEvent(i, dir) {
      const j = i + dir;
      if (j < 0 || j >= sseEvents.value.length) return;
      const arr = sseEvents.value;
      [arr[i], arr[j]] = [arr[j], arr[i]];
    }

    function onDragStart(kind, i, e) {
      dragState.value = { kind, index: i };
      dragOverIndex.value = i;
      if (e.dataTransfer) {
        e.dataTransfer.effectAllowed = 'move';
        try { e.dataTransfer.setData('text/plain', kind + ':' + i); } catch { /* ignore */ }
      }
    }
    function onDragOver(kind, i, e) {
      const st = dragState.value;
      if (!st || st.kind !== kind || st.index === i) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'move';
      dragOverIndex.value = i;
    }
    function resetDrag() {
      dragState.value = null;
      dragOverIndex.value = -1;
    }
    function onDrop(kind, i) {
      const st = dragState.value;
      resetDrag();
      if (!st || st.kind !== kind || st.index === i) return;
      if (kind === 'sse') {
        const arr = sseEvents.value;
        const [item] = arr.splice(st.index, 1);
        arr.splice(i, 0, item);
        return;
      }
      const arr = allVersions.value.slice();
      const [item] = arr.splice(st.index, 1);
      arr.splice(i, 0, item);
      applyOrder(arr.map(v => v.id), t('版本顺序已更新'));
    }

    function notifySaved() {
      const name = selMeta.value?.name || t('源本');
      if (selMeta.value?.active) actions.notify(t('已保存，下次命中将返回新内容'));
      else actions.notify(t('已保存到「{name}」；当前生效的是「{active}」，可在版本列表点“设为生效”', {
        name, active: activeVersionName.value,
      }), 'info', 5600);
    }

    // saveContent 统一保存当前选中版本的内容。
    async function saveContent(payload) {
      const hash = detail.value.key_hash;
      renamingID.value = '';
      if (selID.value === 'original') {
        detail.value = await api.updateEntry(hash, payload);
      } else {
        variantDetail.value = await api.updateVariant(hash, selID.value, payload);
      }
      await loadVersions(hash);
      resetSSEEvents();
      actions.loadEntries({ silent: true });
      actions.loadStats({ silent: true });
    }

    async function saveSSE() {
      if (!view.value || sseSaving.value) return;
      if (!sseEvents.value.length) {
        actions.notify(t('至少保留一个事件'), 'error');
        return;
      }
      const empty = sseEvents.value.findIndex(e => !String(e.text || '').trim());
      if (empty >= 0) {
        actions.notify(t('第 {n} 个事件为空，请填写或删除', { n: empty + 1 }), 'error');
        return;
      }
      sseSaving.value = true;
      try {
        const blocks = sseEvents.value.map(e => String(e.text || ''));
        const delays = sseEvents.value.map(e => Math.max(0, Math.round(Number(e.delay) || 0)));
        await saveContent({ blocks, delays });
        sseEditing.value = false;
        notifySaved();
      } catch (e) {
        actions.notify(t('保存失败：{msg}', { msg: e.message }), 'error', 5200);
      } finally {
        sseSaving.value = false;
      }
    }

    function startBodyEdit() {
      if (!view.value) return;
      if (viewBinary.value || viewTruncated.value) {
        actions.notify(t('内容为二进制或已截断，请使用“替换文件”上传完整响应'), 'error', 4800);
        return;
      }
      editStatus.value = Number(view.value.status) || 200;
      editContentType.value = view.value.content_type || '';
      editBody.value = view.value.body || '';
      sseEditing.value = false;
      bodyEditing.value = true;
    }
    function cancelBodyEdit() {
      bodyEditing.value = false;
    }
    async function saveBodyEdit() {
      if (bodySaving.value) return;
      const status = Number(editStatus.value);
      if (!Number.isInteger(status) || status < 100 || status > 599) {
        actions.notify(t('状态码需在 100-599 之间'), 'error');
        return;
      }
      bodySaving.value = true;
      try {
        await saveContent({
          status,
          content_type: String(editContentType.value || '').trim(),
          body: editBody.value,
        });
        bodyEditing.value = false;
        notifySaved();
      } catch (e) {
        actions.notify(t('保存失败：{msg}', { msg: e.message }), 'error', 5200);
      } finally {
        bodySaving.value = false;
      }
    }

    function pickFile() {
      filePicker.value?.click();
    }
    async function onFilePicked(ev) {
      const file = ev.target.files?.[0];
      ev.target.value = '';
      if (!file || !view.value) return;
      if (file.size > 3 * 1024 * 1024) {
        actions.notify(t('文件超过 3 MB（响应体上限 4 MB，Base64 编码会额外占用空间）'), 'error', 5600);
        return;
      }
      try {
        const buf = await file.arrayBuffer();
        let ct = String(view.value.content_type || '');
        if (!ct || /^text\/|json|xml|javascript|event-stream/i.test(ct)) ct = 'application/octet-stream';
        await saveContent({ content_type: ct, body_base64: bufferToBase64(buf) });
        actions.notify(t('已用 {name} 替换响应体（{size}）', { name: file.name, size: fmtBytes(file.size) }));
      } catch (e) {
        actions.notify(t('替换失败：{msg}', { msg: e.message }), 'error', 5200);
      }
    }

    async function loadVersions(hash) {
      versions.value = await api.entryVariants(hash || detail.value?.key_hash);
      return versions.value;
    }

    async function selectVersion(id) {
      if (!detail.value) return;
      bodyEditing.value = false;
      sseEditing.value = false;
      renamingID.value = '';
      selID.value = id;
      detailTab.value = 'body';
      if (id === 'original') {
        variantDetail.value = null;
        resetSSEEvents();
        return;
      }
      if (variantDetail.value?.id === id) {
        resetSSEEvents();
        return;
      }
      variantLoading.value = true;
      variantDetail.value = null;
      try {
        variantDetail.value = await api.variant(detail.value.key_hash, id);
        resetSSEEvents();
      } catch (e) {
        actions.notify(t('读取副本失败：{msg}', { msg: e.message }), 'error', 4800);
        selID.value = 'original';
        variantDetail.value = null;
        resetSSEEvents();
      } finally {
        variantLoading.value = false;
      }
    }

    async function createVariant() {
      if (!detail.value || creatingVariant.value) return;
      creatingVariant.value = true;
      try {
        const fromName = selMeta.value?.name || t('源本');
        const v = await api.createVariant(detail.value.key_hash, selID.value || 'original', '');
        await loadVersions();
        await selectVersion(v.id);
        renamingID.value = v.id;
        renameText.value = v.name;
        actions.notify(t('已从「{name}」创建副本，修改后点“设为生效”即可用于回放', { name: fromName }), 'info', 5600);
      } catch (e) {
        actions.notify(t('创建副本失败：{msg}', { msg: e.message }), 'error', 5200);
      } finally {
        creatingVariant.value = false;
      }
    }

    function startRename(v) {
      renamingID.value = v.id;
      renameText.value = v.name;
    }
    async function saveRename(v) {
      const name = renameText.value.trim();
      if (!name) {
        actions.notify(t('版本名称不能为空'), 'error');
        return;
      }
      try {
        const updated = await api.updateVariant(detail.value.key_hash, v.id, { name });
        renamingID.value = '';
        await loadVersions();
        if (variantDetail.value?.id === v.id) variantDetail.value = { ...variantDetail.value, name: updated.name };
        actions.notify(t('已重命名为「{name}」', { name }));
      } catch (e) {
        actions.notify(t('重命名失败：{msg}', { msg: e.message }), 'error', 4800);
      }
    }

    async function applyOrder(ids, message) {
      try {
        versions.value = await api.reorderVariants(detail.value.key_hash, ids);
        actions.notify(message || t('版本顺序已更新，生效版本：{name}', { name: activeVersionName.value }));
      } catch (e) {
        actions.notify(t('调整失败：{msg}', { msg: e.message }), 'error', 5200);
      }
    }
    function moveVersion(i, dir) {
      const arr = allVersions.value.slice();
      const j = i + dir;
      if (j < 0 || j >= arr.length) return;
      [arr[i], arr[j]] = [arr[j], arr[i]];
      applyOrder(arr.map(v => v.id), t('版本顺序已更新'));
    }
    function activateVersion(v) {
      if (v.active) return;
      const ids = [v.id, ...allVersions.value.filter(x => x.id !== v.id).map(x => x.id)];
      applyOrder(ids, t('「{name}」已设为生效版本', { name: v.name }));
    }
    async function removeVersion(v) {
      const ok = await actions.askConfirm(t('确定删除副本「{name}」？删除后不可恢复。', { name: v.name }), {
        title: t('删除副本'), okText: t('删除'),
      });
      if (!ok) return;
      try {
        await api.deleteVariant(detail.value.key_hash, v.id);
        if (selID.value === v.id) {
          selID.value = 'original';
          variantDetail.value = null;
        }
        await loadVersions();
        const active = versions.value?.active_id || 'original';
        const exists = allVersions.value.some(x => x.id === selID.value);
        await selectVersion(exists ? selID.value : active);
        actions.notify(t('副本已删除'));
      } catch (e) {
        actions.notify(t('删除失败：{msg}', { msg: e.message }), 'error', 4800);
      }
    }

    const doSearch = debounce(() => {
      const q = search.value.trim();
      if (q === state.entriesQuery) return;
      state.entriesQuery = q;
      state.entriesOffset = 0;
      actions.loadEntries({ silent: true });
    }, 320);
    watch(search, doSearch);

    function batchPayload(dryRun) {
      const base = batchScope.value === 'filter'
        ? { rule_id: batchFilters.value.rule_id, q: batchFilters.value.q, method: batchFilters.value.method }
        : {};
      const payload = { ...base, key: batchKey.value.trim(), match: batchMatch.value };
      if (dryRun) payload.dry_run = true;
      return payload;
    }

    const previewBatch = debounce(async () => {
      if (!batchOpen.value) return;
      batchPreviewError.value = '';
      if (!batchHasFilter.value) {
        batchPreview.value = { count: 0, bytes: 0 };
        batchPreviewLoading.value = false;
        return;
      }
      batchPreviewLoading.value = true;
      try {
        batchPreview.value = await api.batchDeleteEntries(batchPayload(true));
      } catch (e) {
        batchPreview.value = { count: 0, bytes: 0 };
        batchPreviewError.value = e.message;
      } finally {
        batchPreviewLoading.value = false;
      }
    }, 260);
    watch([batchOpen, batchScope, batchKey, batchMatch], previewBatch);

    function openBatch() {
      batchFilters.value = {
        rule_id: state.entriesRule,
        q: state.entriesQuery,
        method: state.entriesMethod,
      };
      batchScope.value = 'filter';
      batchKey.value = '';
      batchMatch.value = 'contains';
      batchPreview.value = { count: 0, bytes: 0 };
      batchPreviewError.value = '';
      batchOpen.value = true;
    }
    function closeBatch() {
      batchOpen.value = false;
      batchPreview.value = { count: 0, bytes: 0 };
      batchPreviewError.value = '';
    }
    async function submitBatch() {
      if (!batchHasFilter.value || batchDeleting.value) return;
      batchDeleting.value = true;
      try {
        const preview = await api.batchDeleteEntries(batchPayload(true));
        if (!preview.count) {
          batchPreview.value = { count: 0, bytes: 0 };
          actions.notify(t('没有匹配的缓存'), 'info');
          return;
        }
        const ok = await actions.askConfirm(
          t('将删除 {count} 条缓存（约 {size}），删除后下一次相同请求会重新回源，且不可撤销。', {
            count: preview.count, size: fmtBytes(preview.bytes),
          }),
          { title: t('批量清理缓存'), okText: t('删除 {n} 条', { n: preview.count }) },
        );
        if (!ok) return;
        const res = await actions.batchDeleteEntries(batchPayload(false));
        if (!res) return;
        actions.notify(t('已删除 {count} 条缓存，释放 {size}', { count: res.count || 0, size: fmtBytes(res.bytes) }), 'success', 4200);
        closeBatch();
        closeDetail();
      } catch (e) {
        actions.notify(t('批量清理失败：{msg}', { msg: e.message }), 'error', 5200);
      } finally {
        batchDeleting.value = false;
      }
    }

    function sizeTitle(e) {
      const current = Number(e?.body_size || 0);
      const total = Number(e?.storage_bytes || current);
      const extra = total - current;
      return extra > 0
        ? t('含全部响应版本：当前版本 {current}，全部版本合计 {total}', { current: fmtBytes(current), total: fmtBytes(total) })
        : t('响应体大小 {size}', { size: fmtBytes(current) });
    }

    function reload(reset = false) {
      if (reset) state.entriesOffset = 0;
      actions.loadEntries({ silent: false });
      actions.loadStats({ silent: true });
    }
    function onRuleFilter() {
      state.entriesOffset = 0;
      actions.loadEntries({ silent: true });
    }
    function onMethodFilter() {
      state.entriesOffset = 0;
      actions.loadEntries({ silent: true });
    }
    function onLimit() {
      state.entriesOffset = 0;
      actions.loadEntries({ silent: true });
    }
    function prevPage() {
      if (state.entriesOffset <= 0) return;
      state.entriesOffset = Math.max(0, state.entriesOffset - state.entriesLimit);
      actions.loadEntries({ silent: true });
    }
    function nextPage() {
      if (state.entriesOffset + state.entriesLimit >= total.value) return;
      state.entriesOffset += state.entriesLimit;
      actions.loadEntries({ silent: true });
    }
    async function openEntry(entry) {
      await openByHash(entry?.key_hash);
    }
    async function openByHash(hash) {
      if (!hash) return;
      detailTab.value = 'body';
      detail.value = null;
      detailError.value = '';
      detailLoading.value = true;
      bodyEditing.value = false;
      sseEditing.value = false;
      sseEvents.value = [];
      versions.value = null;
      variantDetail.value = null;
      variantLoading.value = false;
      renamingID.value = '';
      selID.value = 'original';
      try {
        detail.value = await api.entry(hash);
        await loadVersions(hash);
        const active = versions.value?.active_id || 'original';
        selID.value = active;
        if (active !== 'original') {
          variantDetail.value = await api.variant(hash, active);
        }
        resetSSEEvents();
      } catch (e) {
        detailError.value = e.message;
      } finally {
        detailLoading.value = false;
      }
    }
    function closeDetail() {
      detail.value = null;
      detailError.value = '';
      detailLoading.value = false;
      bodyEditing.value = false;
      sseEditing.value = false;
      sseEvents.value = [];
      versions.value = null;
      variantDetail.value = null;
      variantLoading.value = false;
      renamingID.value = '';
      selID.value = 'original';
    }
    async function removeEntry(entry) {
      const ok = await actions.deleteEntry(entry.key_hash || entry.hash);
      if (ok && detail.value?.key_hash === (entry.key_hash || entry.hash)) closeDetail();
    }
    async function removeDetail() {
      if (!detail.value) return;
      const ok = await actions.deleteEntry(detail.value.key_hash);
      if (ok) closeDetail();
    }
    async function flushCurrent() {
      await actions.flushCache(state.entriesRule);
    }
    function varLabel(name) {
      return '${' + name + '}';
    }
    function openCopy() {
      copyVars.value = Object.entries(detail.value?.vars || {}).map(([name, value]) => {
        const redacted = value === '***';
        return { name, value: redacted ? '' : String(value ?? ''), redacted };
      });
      copyError.value = '';
      copyOpen.value = true;
    }
    function closeCopy() {
      copyOpen.value = false;
      copyVars.value = [];
      copyError.value = '';
    }
    async function submitCopy() {
      if (!detail.value || copySaving.value) return;
      const vars = {};
      for (const v of copyVars.value) {
        if (v.redacted && !v.value.trim()) {
          copyError.value = t('请为 {name} 填写新值', { name: varLabel(v.name) });
          return;
        }
        vars[v.name] = v.value;
      }
      copySaving.value = true;
      copyError.value = '';
      try {
        const created = await api.copyEntry(detail.value.key_hash, vars);
        closeCopy();
        actions.notify(t('已创建缓存副本：{key}', { key: truncate(created.key_display, 48) }), 'success', 4600);
        await Promise.all([
          actions.loadEntries({ silent: true }),
          actions.loadStats({ silent: true }),
          actions.loadRules({ silent: true }),
        ]);
        await openByHash(created.key_hash);
      } catch (e) {
        copyError.value = e.message;
      } finally {
        copySaving.value = false;
      }
    }
    function openRaw() {
      if (!detail.value) return;
      window.open('api/entries/' + encodeURIComponent(detail.value.key_hash) + '/body', '_blank', 'noopener');
    }
    function entryURL(e) {
      return e?.target_url || '';
    }

    watch(() => state.cacheJump, (jump) => {
      if (!jump?.hash) return;
      const hash = jump.hash;
      state.cacheJump = null;
      openByHash(hash);
    }, { immediate: true });

    onMounted(() => {
      if (!state.rulesLoaded) actions.loadRules({ silent: true });
      actions.loadEntries({ silent: false });
      actions.loadStats({ silent: true });
    });

    return {
      state, actions, search, detail, detailLoading, detailError, detailTab,
      total, items, page, pages, rangeStart, rangeEnd, drawerOpen, drawerTitle, drawerSubtitle,
      filterRule, detailVars, varsJSON, entryURL, rulesByGroup,
      versions, variantDetail, variantLoading, selID, selMeta, allVersions, versionCount,
      activeVersionName, view, viewContentType, viewBinary, viewTruncated, viewIsJSON, viewBody,
      respHeaders, reqHeaders, renamingID, renameText, creatingVariant,
      bodyEditing, bodySaving, editStatus, editContentType, editBody, filePicker,
      canEditBody, canEditSSE,
      isSSE, sseEditing, sseSaving, sseEvents,
      dragState, dragOverIndex, onDragStart, onDragOver, onDrop, resetDrag,
      startSSEEdit, cancelSSEEdit, insertEvent, appendEvent, removeEvent, moveEvent, saveSSE,
      selectVersion, createVariant, startRename, saveRename, moveVersion, activateVersion, removeVersion,
      copyOpen, copyVars, copySaving, copyError, copyVarCount, varLabel, openCopy, closeCopy, submitCopy,
      startBodyEdit, cancelBodyEdit, saveBodyEdit, pickFile, onFilePicked,
      reload, onRuleFilter, onMethodFilter, onLimit, prevPage, nextPage, openEntry, closeDetail,
      removeEntry, removeDetail, flushCurrent, openRaw,
      batchOpen, batchScope, batchFilters, batchKey, batchMatch, batchPreview,
      batchPreviewLoading, batchPreviewError, batchDeleting, batchHasFilter, batchScopeHint,
      openBatch, closeBatch, submitBatch,
      storageBytes, sizeTitle,
      fmtBytes, fmtDate, fmtRelative, truncate,
    };
  },
  template: `
  <div class="view cache-view scroll-view">
    <header class="view-head">
      <div>
        <span class="eyebrow">{{ $t('SQLite · 响应缓存') }}</span>
        <h2>{{ $t('缓存') }}</h2>
        <p>{{ $t('查看已存储的响应、Key 组成与请求快照。删除后下一次相同请求会重新回源。') }}</p>
      </div>
      <div class="view-actions">
        <button class="btn" @click="reload()"><icon name="refresh" :size="16" :class="{ spin: state.entriesLoading }"/>{{ $t('刷新') }}</button>
        <button class="btn" @click="openBatch"><icon name="filter" :size="16"/>{{ $t('批量清理') }}</button>
        <button class="btn btn-danger" @click="flushCurrent">
          <icon name="trash" :size="16"/>{{ filterRule ? $t('清空该规则缓存') : $t('清空全部缓存') }}
        </button>
      </div>
    </header>

    <section class="cache-stats">
      <div class="mini-stat card"><span>{{ $t('条目总数') }}</span><strong>{{ total }}</strong><small>{{ $t('{size} 总占用（含版本）', { size: fmtBytes(state.stats.total_bytes) }) }}</small></div>
      <div class="mini-stat card">
        <span>{{ $t('当前筛选占用') }}</span>
        <strong>{{ fmtBytes(state.entries.bytes) }}</strong>
        <small>{{ $t('{n} 条 · {name}{method}', { n: total, name: filterRule ? $name(filterRule.name) : $t('全部规则'), method: state.entriesMethod ? ' · ' + state.entriesMethod : '' }) }}</small>
      </div>
      <div class="mini-stat card"><span>{{ $t('命中请求') }}</span><strong>{{ state.stats.hits }}</strong><small>{{ $t('累计 HIT / MISS：{hits} / {misses}', { hits: state.stats.hits, misses: state.stats.misses }) }}</small></div>
    </section>

    <div class="filter-bar card">
      <div class="search-box">
        <icon name="search" :size="16"/>
        <input v-model="search" class="search-input" :placeholder="$t('搜索 Key、目标 URL、规则名…')">
        <button v-if="search" class="search-clear" @click="search = ''" :title="$t('清空')"><icon name="close" :size="13"/></button>
      </div>
      <select v-model="state.entriesRule" class="select select-sm" @change="onRuleFilter">
        <option value="">{{ $t('全部规则') }}</option>
        <optgroup v-for="g in rulesByGroup" :key="g.id" :label="g.slug ? $t('{name}（/{slug}）', { name: $name(g.name), slug: g.slug }) : $name(g.name)">
          <option v-for="r in g.rules" :key="r.id" :value="r.id">{{ $name(r.name) }}</option>
        </optgroup>
      </select>
      <select v-model="state.entriesMethod" class="select select-sm" @change="onMethodFilter">
        <option value="">{{ $t('全部方法') }}</option>
        <option v-for="m in ['GET','POST','PUT','PATCH','DELETE','HEAD','OPTIONS']" :key="m" :value="m">{{ m }}</option>
      </select>
      <select v-model.number="state.entriesLimit" class="select select-sm" @change="onLimit">
        <option :value="20">{{ $t('20 条 / 页') }}</option><option :value="50">{{ $t('50 条 / 页') }}</option><option :value="100">{{ $t('100 条 / 页') }}</option>
      </select>
      <span class="toolbar-spacer"></span>
      <span class="muted small">{{ rangeStart }}–{{ rangeEnd }} / {{ total }}</span>
    </div>

    <section class="card table-card">
      <loading-block v-if="state.entriesLoading && !items.length" :rows="6"/>
      <div v-else-if="!items.length" class="card-empty">
        <empty-state icon="database" :title="$t('缓存为空')" :description="$t('通过规则代理请求并命中缓存后，条目会出现在这里。')">
          <button class="btn btn-sm" @click="actions.navigate('/console')">{{ $t('去调试台') }}</button>
        </empty-state>
      </div>
      <div v-else class="table-wrap">
        <table class="table cache-table">
          <thead><tr><th>{{ $t('状态') }}</th><th>{{ $t('方法') }}</th><th>{{ $t('Key / 目标') }}</th><th>{{ $t('规则') }}</th><th class="num">{{ $t('大小') }}</th><th class="num">{{ $t('命中') }}</th><th>{{ $t('创建时间') }}</th><th>{{ $t('过期') }}</th><th></th></tr></thead>
          <tbody>
            <tr v-for="e in items" :key="e.key_hash" class="clickable" @click="openEntry(e)">
              <td><status-badge :status="e.status"/></td>
              <td><method-badge :method="e.method"/></td>
              <td class="key-cell">
                <code class="mono" :title="e.key_display">{{ truncate(e.key_display, 54) }}</code>
                <span class="mono sub" :title="e.target_url">{{ truncate(e.target_url, 70) }}</span>
                <span v-if="e.variant_count" class="badge badge-purple">{{ $t('版本 {n} · {name}', { n: e.variant_count + 1, name: e.active_variant_name || $t('源本') }) }}</span>
              </td>
              <td class="ellipsis" :title="$name(e.rule_name)">{{ $name(e.rule_name) || '—' }}</td>
              <td class="num muted" :title="sizeTitle(e)">{{ fmtBytes(e.storage_bytes || e.body_size) }}</td>
              <td class="num"><span class="hits-pill" :class="{ hot: e.hits > 0 }">{{ e.hits || 0 }}</span></td>
              <td class="muted small nowrap" :title="fmtDate(e.created_at)">{{ fmtRelative(e.created_at) }}</td>
              <td class="muted small nowrap">{{ e.expires_at ? fmtDate(e.expires_at) : $t('永不过期') }}</td>
              <td class="row-actions">
                <button class="btn btn-ghost btn-icon btn-sm danger-hover" :title="$t('删除缓存')" @click.stop="removeEntry(e)"><icon name="trash" :size="14"/></button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <footer v-if="total" class="pager">
        <span class="muted small">{{ $t('第 {page} / {pages} 页', { page, pages }) }}</span>
        <div class="toolbar-spacer"></div>
        <button class="btn btn-sm" :disabled="state.entriesOffset <= 0" @click="prevPage"><icon name="chevronLeft" :size="14"/>{{ $t('上一页') }}</button>
        <button class="btn btn-sm" :disabled="state.entriesOffset + state.entriesLimit >= total" @click="nextPage">{{ $t('下一页') }}<icon name="chevronRight" :size="14"/></button>
      </footer>
    </section>

    <side-drawer :open="drawerOpen" :title="drawerTitle" :subtitle="drawerSubtitle" wide @close="closeDetail">
      <template #eyebrow><span class="eyebrow">{{ $t('缓存条目') }}</span></template>
      <div v-if="detailLoading" class="drawer-loading"><span class="spinner"></span><span>{{ $t('读取缓存详情…') }}</span></div>
      <div v-else-if="detailError" class="alert alert-error"><icon name="alert" :size="17"/><span>{{ detailError }}</span></div>
      <template v-else-if="detail">
        <div class="drawer-meta-grid">
          <div><span>{{ $t('方法') }}</span><method-badge :method="detail.method"/></div>
          <div><span>{{ $t('当前版本') }}</span><strong>{{ selMeta.name || $t('源本') }}</strong></div>
          <div><span>{{ $t('状态') }}</span><status-badge :status="selMeta.status"/></div>
          <div><span>{{ $t('大小') }}</span><strong>{{ fmtBytes(selMeta.body_size) }}</strong></div>
          <div><span>{{ $t('条目占用') }}</span><strong :title="$t('含 {n} 个副本', { n: versionCount })">{{ fmtBytes(storageBytes) }}</strong></div>
          <div><span>{{ $t('命中次数') }}</span><strong>{{ detail.hits || 0 }}</strong></div>
          <div><span>{{ $t('过期时间') }}</span><strong>{{ detail.expires_at ? fmtDate(detail.expires_at) : $t('永不过期') }}</strong></div>
        </div>

        <div class="version-panel">
          <div class="detail-block-head">
            <div class="inline-meta">
              <icon name="layers" :size="15"/>
              <h4>{{ $t('响应版本') }}</h4>
              <span class="badge badge-muted">{{ $t('{n} 个副本', { n: versionCount }) }}</span>
              <span class="badge badge-green" v-if="activeVersionName">{{ $t('生效：{name}', { name: activeVersionName }) }}</span>
            </div>
            <button class="btn btn-sm" :disabled="creatingVariant" @click="createVariant">
              <icon name="plus" :size="14"/>{{ $t('新建副本') }}
            </button>
          </div>
          <p class="field-hint">{{ $t('按优先级从高到低排列，第一位用于正常 / 拦截模式的缓存回放。源本也参与排序。') }}</p>
          <div class="version-list">
            <div v-for="(v, i) in allVersions" :key="v.id" class="version-row"
              :class="{ active: v.active, selected: selID === v.id, dragging: dragState && dragState.kind === 'version' && dragState.index === i, 'drag-over': dragState && dragState.kind === 'version' && dragState.index !== i && dragOverIndex === i }"
              @dragover="onDragOver('version', i, $event)" @drop.prevent="onDrop('version', i)" @dragend="resetDrag">
              <span class="drag-handle" draggable="true" :title="$t('拖拽调整版本顺序')" @dragstart.stop="onDragStart('version', i, $event)"><icon name="grip" :size="14"/></span>
              <button class="version-main" @click="selectVersion(v.id)">
                <span class="version-rank">{{ i + 1 }}</span>
                <span class="version-name" :title="v.name">{{ v.name }}</span>
                <span v-if="v.active" class="badge badge-green">{{ $t('生效') }}</span>
                <span v-if="v.id === 'original'" class="badge badge-muted">{{ $t('源本') }}</span>
                <span class="badge badge-muted">{{ v.status }}</span>
                <span class="muted small">{{ fmtBytes(v.body_size) }}</span>
                <span v-if="v.sse_events" class="badge badge-purple"><icon name="zap" :size="11"/>SSE {{ v.sse_events }}</span>
              </button>
              <div class="inline-actions">
                <button class="btn btn-sm btn-ghost" :disabled="i === 0" :title="$t('上移')" @click.stop="moveVersion(i, -1)">↑</button>
                <button class="btn btn-sm btn-ghost" :disabled="i === allVersions.length - 1" :title="$t('下移')" @click.stop="moveVersion(i, 1)">↓</button>
                <button v-if="!v.active" class="btn btn-sm btn-ghost" :title="$t('设为生效版本')" @click.stop="activateVersion(v)">
                  <icon name="checkCircle" :size="14"/>{{ $t('生效') }}
                </button>
                <button v-if="v.id !== 'original'" class="btn btn-sm btn-ghost" :title="$t('重命名')" @click.stop="startRename(v)">
                  <icon name="edit" :size="14"/>
                </button>
                <button v-if="v.id !== 'original'" class="btn btn-sm btn-ghost danger-hover" :title="$t('删除副本')" @click.stop="removeVersion(v)">
                  <icon name="trash" :size="14"/>
                </button>
              </div>
              <div v-if="renamingID === v.id" class="version-rename">
                <input v-model="renameText" class="input input-sm" maxlength="100" :placeholder="$t('版本名称')"
                  @keyup.enter="saveRename(v)" @keyup.esc="renamingID = ''">
                <button class="btn btn-sm btn-primary" @click="saveRename(v)">{{ $t('保存') }}</button>
                <button class="btn btn-sm" @click="renamingID = ''">{{ $t('取消') }}</button>
              </div>
            </div>
          </div>
        </div>

        <div class="detail-block">
          <div class="detail-block-head">
            <h4>{{ $t('缓存 Key') }}</h4>
            <copy-button :text="detail.key_display" label="Key" icon-only/>
          </div>
          <code class="detail-code mono">{{ detail.key_display }}</code>
        </div>
        <div class="detail-block">
          <div class="detail-block-head">
            <h4>{{ $t('目标 URL') }}</h4>
            <copy-button :text="detail.target_url" label="URL" icon-only/>
          </div>
          <code class="detail-code mono">{{ detail.target_url }}</code>
        </div>
        <div v-if="detailVars.length" class="detail-block">
          <div class="detail-block-head">
            <h4>{{ $t('命中变量') }}</h4>
            <copy-button :text="varsJSON" :label="$t('变量')" icon-only/>
          </div>
          <div class="vars-list">
            <span v-for="v in detailVars" :key="v.name" class="var-pill">
              <b>{{ '$' + '{' + v.name + '}' }}</b><span>{{ v.value }}</span>
            </span>
          </div>
        </div>

        <div class="drawer-tabs">
          <button :class="{ active: detailTab === 'body' }" @click="detailTab = 'body'">{{ $t('响应 Body') }}</button>
          <button :class="{ active: detailTab === 'headers' }" @click="detailTab = 'headers'">{{ $t('响应 Headers') }} <span>{{ respHeaders.length }}</span></button>
          <button :class="{ active: detailTab === 'reqbody' }" @click="detailTab = 'reqbody'">{{ $t('请求 Body') }}</button>
          <button :class="{ active: detailTab === 'reqheaders' }" @click="detailTab = 'reqheaders'">{{ $t('请求 Headers') }} <span>{{ reqHeaders.length }}</span></button>
        </div>

        <div v-if="detailTab === 'body'" class="detail-tab">
          <div class="detail-block-head">
            <div class="inline-meta">
              <span class="badge badge-muted">{{ viewContentType || 'unknown' }}</span>
              <span v-if="isSSE" class="badge badge-purple"><icon name="zap" :size="12"/>{{ $t('SSE · {n} 事件', { n: sseEvents.length }) }}</span>
              <span v-if="viewBinary" class="badge badge-amber">{{ $t('二进制 / base64') }}</span>
              <span v-if="viewTruncated" class="badge badge-amber">{{ $t('已截断') }}</span>
            </div>
            <div class="inline-actions">
              <template v-if="bodyEditing">
                <button class="btn btn-sm" :disabled="bodySaving" @click="cancelBodyEdit">{{ $t('取消') }}</button>
                <button class="btn btn-sm btn-primary" :disabled="bodySaving" @click="saveBodyEdit">
                  <icon :name="bodySaving ? 'refresh' : 'check'" :size="14" :class="{ spin: bodySaving }"/>{{ bodySaving ? $t('保存中') : $t('保存内容') }}
                </button>
              </template>
              <template v-else-if="sseEditing">
                <button class="btn btn-sm" :disabled="sseSaving" @click="cancelSSEEdit">{{ $t('取消') }}</button>
                <button class="btn btn-sm btn-primary" :disabled="sseSaving" @click="saveSSE">
                  <icon :name="sseSaving ? 'refresh' : 'check'" :size="14" :class="{ spin: sseSaving }"/>{{ sseSaving ? $t('保存中') : $t('保存事件') }}
                </button>
              </template>
              <template v-else>
                <button v-if="isSSE" class="btn btn-sm btn-primary" :disabled="!canEditSSE"
                  :title="canEditSSE ? $t('按事件修改缓存内容') : $t('内容已截断或为二进制，无法编辑')" @click="startSSEEdit">
                  <icon name="edit" :size="14"/>{{ $t('编辑事件') }}
                </button>
                <button v-else class="btn btn-sm btn-primary" :disabled="!canEditBody"
                  :title="canEditBody ? $t('直接修改状态码、Content-Type 与响应内容') : $t('内容已截断或为二进制，请使用替换文件')" @click="startBodyEdit">
                  <icon name="edit" :size="14"/>{{ $t('编辑内容') }}
                </button>
                <button class="btn btn-sm" :title="$t('上传完整文件覆盖响应体（二进制）')" @click="pickFile">
                  <icon name="external" :size="14"/>{{ $t('替换文件') }}
                </button>
                <button class="btn btn-sm btn-ghost" @click="actions.copyToClipboard(view?.body || '', $t('响应 Body'))"><icon name="copy" :size="14"/>{{ $t('复制') }}</button>
                <button v-if="selID === 'original'" class="btn btn-sm btn-ghost" @click="openRaw"><icon name="external" :size="14"/>{{ $t('原始') }}</button>
              </template>
            </div>
          </div>

          <div v-if="variantLoading" class="drawer-loading"><span class="spinner"></span><span>{{ $t('读取副本内容…') }}</span></div>

          <template v-else-if="bodyEditing">
            <div class="edit-grid">
              <label class="field"><span>{{ $t('状态码') }}</span>
                <input v-model.number="editStatus" class="input input-sm" type="number" min="100" max="599">
              </label>
              <label class="field"><span>Content-Type</span>
                <input v-model="editContentType" class="input input-sm" placeholder="application/json">
              </label>
            </div>
            <textarea v-model="editBody" class="code-input body-editor" spellcheck="false" :placeholder="$t('响应内容')"></textarea>
            <p class="field-hint">{{ $t('保存后立即作用于当前版本（{name}），后续命中缓存时会返回新内容。', { name: selMeta.name || $t('源本') }) }}</p>
          </template>

          <template v-else-if="sseEditing">
            <p class="field-hint sse-edit-hint">{{ $t('每个事件块是一个完整的') }} <code>event</code> / <code>data</code> {{ $t('片段，块之间以空行分隔。可修改、删除、拖拽手柄调整顺序，或在任意事件后插入。间隔仅在规则选择「按原事件间隔」回放时生效。') }}</p>
            <div class="sse-editor">
              <div v-for="(ev, i) in sseEvents" :key="ev.id" class="sse-event"
                :class="{ dragging: dragState && dragState.kind === 'sse' && dragState.index === i, 'drag-over': dragState && dragState.kind === 'sse' && dragState.index !== i && dragOverIndex === i }"
                @dragover="onDragOver('sse', i, $event)" @drop.prevent="onDrop('sse', i)" @dragend="resetDrag">
                <div class="sse-event-head">
                  <span class="drag-handle" draggable="true" :title="$t('拖拽调整事件顺序')" @dragstart.stop="onDragStart('sse', i, $event)"><icon name="grip" :size="15"/></span>
                  <span class="sse-event-index">{{ $t('事件 {n}', { n: i + 1 }) }}</span>
                  <label class="sse-delay" :title="$t('回放该事件前等待的时间（仅按原事件间隔模式）')">
                    <span>{{ $t('等待') }}</span>
                    <input v-model.number="ev.delay" type="number" min="0" step="50" class="input input-sm">
                    <span>ms</span>
                  </label>
                  <span class="toolbar-spacer"></span>
                  <button class="btn btn-sm btn-ghost" :disabled="i === 0" :title="$t('上移')" @click="moveEvent(i, -1)">↑</button>
                  <button class="btn btn-sm btn-ghost" :disabled="i === sseEvents.length - 1" :title="$t('下移')" @click="moveEvent(i, 1)">↓</button>
                  <button class="btn btn-sm btn-ghost" @click="insertEvent(i + 1)"><icon name="plus" :size="13"/>{{ $t('在此后插入') }}</button>
                  <button class="btn btn-sm btn-ghost danger-hover" :title="$t('删除该事件')" @click="removeEvent(i)"><icon name="trash" :size="13"/></button>
                </div>
                <textarea v-model="ev.text" class="code-input sse-event-text" spellcheck="false"
                  :placeholder="$t('data: 内容')"></textarea>
              </div>
            </div>
            <button class="add-row" @click="appendEvent"><icon name="plus" :size="14"/>{{ $t('追加事件') }}</button>
          </template>

          <template v-else>
            <json-block v-if="!viewBinary" :text="view?.body || ''" :content-type="viewContentType" :empty-text="$t('（响应体为空）')"/>
            <pre v-else class="code">{{ view?.body }}</pre>
            <p v-if="viewTruncated" class="field-hint warn">{{ $t('内容超过展示上限（256 KB）已截断，无法在线编辑文本；可使用“替换文件”上传完整响应体。') }}</p>
            <p v-else-if="viewBinary" class="field-hint">{{ $t('二进制响应只能整体替换：点击“替换文件”上传完整文件，不能按文本修改。') }}</p>
          </template>
        </div>

        <div v-else-if="detailTab === 'headers'" class="detail-tab">
          <p v-if="selID !== 'original'" class="field-hint">{{ $t('以下为副本「{name}」的响应头。', { name: selMeta.name }) }}</p>
          <table v-if="respHeaders.length" class="table kv-table"><thead><tr><th>Header</th><th>{{ $t('值') }}</th></tr></thead>
            <tbody><tr v-for="h in respHeaders" :key="h[0] + h[1]"><td class="mono">{{ h[0] }}</td><td class="mono wrap">{{ h[1] }}</td></tr></tbody>
          </table>
          <p v-else class="muted small">{{ $t('没有记录响应头。') }}</p>
        </div>

        <div v-else-if="detailTab === 'reqbody'" class="detail-tab">
          <div class="detail-block-head">
            <div class="inline-meta">
              <span class="muted small">{{ $t('请求体大小 {size}', { size: fmtBytes(detail.req_body_size) }) }}</span>
              <span v-if="detail.req_body_truncated" class="badge badge-amber">{{ $t('已截断') }}</span>
              <span v-if="detail.req_body_binary" class="badge badge-amber">{{ $t('二进制 / base64') }}</span>
            </div>
            <copy-button :text="detail.req_body" :label="$t('请求 Body')" icon-only/>
          </div>
          <json-block v-if="!detail.req_body_binary" :text="detail.req_body" :empty-text="$t('（请求体为空）')"/>
          <pre v-else class="code">{{ detail.req_body }}</pre>
        </div>

        <div v-else class="detail-tab">
          <table v-if="reqHeaders.length" class="table kv-table"><thead><tr><th>Header</th><th>{{ $t('值') }}</th></tr></thead>
            <tbody><tr v-for="h in reqHeaders" :key="h[0] + h[1]"><td class="mono">{{ h[0] }}</td><td class="mono wrap">{{ h[1] }}</td></tr></tbody>
          </table>
          <p v-else class="muted small">{{ $t('没有记录请求头。') }}</p>
        </div>
      </template>
      <template #footer>
        <button class="btn btn-danger" :disabled="!detail" @click="removeDetail"><icon name="trash" :size="15"/>{{ versionCount ? $t('删除缓存（含副本）') : $t('删除缓存') }}</button>
        <button class="btn" :disabled="!detail || !copyVarCount"
          :title="copyVarCount ? $t('修改变量值，生成一条新的缓存 Key') : $t('该缓存没有命中变量，无法生成新的 Key')"
          @click="openCopy"><icon name="copy" :size="15"/>{{ $t('按新变量复制') }}</button>
        <div class="toolbar-spacer"></div>
        <button class="btn" @click="closeDetail">{{ $t('关闭') }}</button>
      </template>
    </side-drawer>

    <div v-if="batchOpen" class="modal-backdrop" @click.self="closeBatch">
      <div class="modal-panel card" role="dialog" aria-modal="true">
        <header class="modal-panel-head">
          <div>
            <span class="eyebrow">{{ $t('缓存清理') }}</span>
            <h3>{{ $t('按 Key 批量删除') }}</h3>
          </div>
          <button class="btn btn-ghost btn-icon" @click="closeBatch" :title="$t('关闭')"><icon name="close" :size="16"/></button>
        </header>
        <div class="modal-panel-body">
          <div class="field">
            <span>{{ $t('清理范围') }}</span>
            <div class="segmented">
              <button :class="{ active: batchScope === 'filter' }" @click="batchScope = 'filter'">{{ $t('当前筛选') }}</button>
              <button :class="{ active: batchScope === 'all' }" @click="batchScope = 'all'">{{ $t('全部规则') }}</button>
            </div>
            <small class="field-hint">{{ batchScopeHint }}</small>
          </div>
          <div class="edit-grid">
            <label class="field"><span>{{ $t('Key 匹配') }}</span>
              <select v-model="batchMatch" class="select select-sm">
                <option value="contains">{{ $t('包含') }}</option>
                <option value="prefix">{{ $t('前缀') }}</option>
                <option value="suffix">{{ $t('后缀') }}</option>
                <option value="exact">{{ $t('精确等于') }}</option>
              </select>
            </label>
            <label class="field"><span>{{ $t('Key 内容') }}</span>
              <input v-model="batchKey" class="input mono" spellcheck="false"
                :placeholder="$t('留空表示不限制 Key')">
            </label>
          </div>
          <p class="field-hint">{{ $t('Key 条件同时匹配列表里展示的 Key 与 SHA-256；匹配区分大小写，精确匹配需完整填写。') }}</p>
          <div class="batch-preview" :class="{ empty: !batchPreview.count && !batchPreviewError }">
            <icon name="database" :size="16"/>
            <span v-if="batchPreviewLoading">{{ $t('正在统计匹配结果…') }}</span>
            <span v-else-if="batchPreviewError">{{ batchPreviewError }}</span>
            <span v-else-if="batchPreview.count">{{ $t('将删除') }} <b>{{ batchPreview.count }}</b> {{ $t('条缓存，释放约') }} <b>{{ fmtBytes(batchPreview.bytes) }}</b></span>
            <span v-else-if="!batchHasFilter">{{ $t('请选择筛选条件或填写 Key') }}</span>
            <span v-else>{{ $t('没有匹配的缓存') }}</span>
          </div>
          <div v-if="batchScope === 'all' && !batchKey.trim()" class="alert alert-warning">
            <icon name="alert" :size="16"/>
            <span>{{ $t('「全部规则」范围必须填写 Key 条件；只想清空一切时请用页面右上角的「清空全部缓存」。') }}</span>
          </div>
        </div>
        <footer class="modal-panel-foot">
          <button class="btn" @click="closeBatch">{{ $t('取消') }}</button>
          <button class="btn btn-danger" :disabled="batchDeleting || !batchHasFilter || !batchPreview.count" @click="submitBatch">
            <icon :name="batchDeleting ? 'refresh' : 'trash'" :size="15" :class="{ spin: batchDeleting }"/>
            {{ batchDeleting ? $t('处理中…') : $t('删除匹配缓存') }}
          </button>
        </footer>
      </div>
    </div>

    <div v-if="copyOpen" class="modal-backdrop" @click.self="closeCopy">
      <div class="modal-panel card" role="dialog" aria-modal="true">
        <header class="modal-panel-head">
          <div>
            <span class="eyebrow">{{ $t('缓存副本') }}</span>
            <h3>{{ $t('按新的命中变量创建') }}</h3>
          </div>
          <button class="btn btn-ghost btn-icon" @click="closeCopy" :title="$t('关闭')"><icon name="close" :size="16"/></button>
        </header>
        <div class="modal-panel-body">
          <p class="muted small">{{ $t('修改变量后会按规则重新计算缓存 Key，并复制当前生效版本的响应（状态码、Headers、Body 与 SSE 事件间隔）。未修改的变量沿用原值。') }}</p>
          <div v-if="copyError" class="alert alert-error"><icon name="alert" :size="16"/><span>{{ copyError }}</span></div>
          <label v-for="v in copyVars" :key="v.name" class="field">
            <span>{{ varLabel(v.name) }}<em v-if="v.redacted">{{ $t('鉴权值未保存') }}</em></span>
            <input v-model="v.value" class="input mono" spellcheck="false"
              :placeholder="v.redacted ? $t('请填写新的值') : $t('变量值')" @keyup.enter="submitCopy">
            <small v-if="v.redacted" class="field-hint">{{ $t('该变量来自鉴权 Header，缓存中只保存了') }} <code>***</code>{{ $t('，必须重新填写。') }}</small>
          </label>
          <p v-if="!copyVars.length" class="muted small">{{ $t('这条缓存没有命中变量，无法生成不同的 Key。') }}</p>
        </div>
        <footer class="modal-panel-foot">
          <button class="btn" @click="closeCopy">{{ $t('取消') }}</button>
          <button class="btn btn-primary" :disabled="copySaving || !copyVars.length" @click="submitCopy">
            <icon :name="copySaving ? 'refresh' : 'copy'" :size="15" :class="{ spin: copySaving }"/>
            {{ copySaving ? $t('复制中…') : $t('创建副本') }}
          </button>
        </footer>
      </div>
    </div>

    <input ref="filePicker" type="file" class="hidden-file" @change="onFilePicked">
  </div>`,
};
