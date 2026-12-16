import { state, actions } from '../store.js';
import { t } from '../i18n.js';
import {
  fmtBytes, fmtDuration, fmtClock, fmtRelative, truncate, isNoBodyMethod, isJSON,
  prettyJSON, uid,
} from '../utils.js';

const { computed, ref, watch, nextTick, onMounted, onBeforeUnmount } = window.Vue;

const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'];

export default {
  name: 'ConsoleView',
  setup() {
    const c = state.console;
    const quickRule = ref('');
    const responseEl = ref(null);
    const mainEl = ref(null);
    const historyOpen = ref(true);
    const methodOpen = ref(false);
    const methodWrap = ref(null);

    const bodyDisabled = computed(() => isNoBodyMethod(c.method));
    const activeParams = computed(() => (c.params || []).filter(p => p.enabled && String(p.name || '').trim()));
    const activeHeaders = computed(() => (c.headers || []).filter(h => h.enabled && String(h.name || '').trim()));
    const fullURL = computed(() => actions.consoleURL(c));
    const responseHeaders = computed(() => c.response?.headers || []);
    const requestHeaderRows = computed(() => Object.entries(c.requestPreview?.headers || {}));
    const responseIsJSON = computed(() => !!c.response && isJSON(c.response.body, c.response.contentType));
    const prettyBody = computed(() => {
      if (!c.response) return '';
      return c.pretty && responseIsJSON.value ? prettyJSON(c.response.body) : c.response.body;
    });
    const responseTabCount = computed(() => responseHeaders.value.length);
    const historyCount = computed(() => (c.history || []).length);

    function chooseMethod(method) {
      c.method = method;
      methodOpen.value = false;
    }
    function onMethodKey(e) {
      const i = METHODS.indexOf(c.method);
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        methodOpen.value = true;
        const step = e.key === 'ArrowDown' ? 1 : -1;
        chooseMethod(METHODS[(i + step + METHODS.length) % METHODS.length]);
      } else if (e.key === 'Escape') {
        methodOpen.value = false;
      } else if (e.key === 'Enter' && !methodOpen.value) {
        e.preventDefault();
        methodOpen.value = true;
      }
    }
    function onDocClick(e) {
      if (methodOpen.value && methodWrap.value && !methodWrap.value.contains(e.target)) methodOpen.value = false;
    }
    function useGroupPrefix(g) {
      const rest = String(c.path || '/').replace(/^\/redirect\/[^/]+/, '') || '/';
      c.path = '/redirect/' + g.slug + (rest.startsWith('/') ? rest : '/' + rest);
    }

    watch(() => c.method, (m) => {
      if (isNoBodyMethod(m) && c.bodyMode !== 'none') c.bodyMode = 'none';
    });

    function addParam() {
      c.params.push({ id: uid('p'), enabled: true, name: '', value: '' });
    }
    function addHeader() {
      c.headers.push({ id: uid('h'), enabled: true, name: '', value: '' });
    }
    function removeRow(list, i) { list.splice(i, 1); }
    function formatBody() {
      if (!c.body.trim()) return;
      const p = prettyJSON(c.body);
      if (p === c.body) {
        actions.notify(t('当前内容不是有效的 JSON'), 'error');
        return;
      }
      c.body = p;
      actions.notify(t('已格式化 JSON'), 'success', 1500);
    }
    async function send() {
      await actions.sendConsole();
      await nextTick();
      if (window.innerWidth < 1100) {
        responseEl.value?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
    }
    async function fillFromRule() {
      if (!quickRule.value) return;
      const rule = state.rules.find(r => r.id === quickRule.value);
      quickRule.value = '';
      if (!rule) return;
      await actions.fillConsoleFromRule(rule);
    }
    function saveAsRule() {
      actions.openRuleDraftFromConsole();
    }
    function copyCurl() {
      actions.copyToClipboard(actions.buildCurl(), 'cURL');
    }
    function copyResponse() {
      if (c.response) actions.copyToClipboard(c.response.body, t('响应 Body'));
    }
    function restore(item) {
      actions.restoreHistory(item);
      actions.notify(t('已载入历史请求'), 'info', 1600);
      if (mainEl.value) mainEl.value.scrollTo({ top: 0, behavior: 'smooth' });
      else window.scrollTo({ top: 0, behavior: 'smooth' });
    }
    async function clearHistory() {
      const ok = await actions.askConfirm(t('清空本地请求历史？这不会影响服务端日志。'), { title: t('清空历史'), okText: t('清空'), danger: false });
      if (ok) {
        actions.clearHistory();
        actions.notify(t('历史已清空'), 'info', 1600);
      }
    }
    function historyPath(h) {
      const p = h.path || '/';
      const pairs = (h.params || []).filter(x => x.enabled !== false && x.name).map(x => `${x.name}=${x.value}`);
      return p + (pairs.length ? '?' + pairs.join('&') : '');
    }
    function onPathKey(e) {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        send();
      }
    }
    function onPathBlur() {
      if (!c.templateMode) actions.extractConsoleQuery();
    }

    onMounted(() => {
      if (!c.path) c.path = '/api/';
      if (!state.rulesLoaded) actions.loadRules({ silent: true });
      if (!state.groupsLoaded) actions.loadGroups({ silent: true });
      document.addEventListener('click', onDocClick);
    });
    onBeforeUnmount(() => document.removeEventListener('click', onDocClick));

    return {
      state, actions, c, quickRule, responseEl, mainEl, historyOpen, methodOpen, methodWrap, METHODS,
      bodyDisabled, activeParams, activeHeaders, fullURL, responseHeaders, requestHeaderRows,
      responseIsJSON, prettyBody, responseTabCount, historyCount,
      addParam, addHeader, removeRow, formatBody, send, fillFromRule, saveAsRule,
      copyCurl, copyResponse, restore, clearHistory, historyPath, onPathKey, onPathBlur,
      chooseMethod, onMethodKey, useGroupPrefix,
      fmtBytes, fmtDuration, fmtClock, fmtRelative, truncate,
    };
  },
  template: `
  <div class="view console-view scroll-view">
    <div class="console-layout">
      <aside class="history-panel card" :class="{ collapsed: !historyOpen }">
        <header class="history-head">
          <div>
            <h3>{{ $t('历史') }}</h3>
            <p>{{ historyCount ? $t('{n} 条本地记录', { n: historyCount }) : $t('仅保存在此浏览器') }}</p>
          </div>
          <div class="history-head-actions">
            <button v-if="historyCount" class="btn btn-ghost btn-icon btn-sm" :title="$t('清空历史')" @click="clearHistory"><icon name="trash" :size="15"/></button>
            <button class="btn btn-ghost btn-icon btn-sm" :title="historyOpen ? $t('收起历史') : $t('展开历史')" @click="historyOpen = !historyOpen">
              <icon :name="historyOpen ? 'chevronUp' : 'chevronDown'" :size="15"/>
            </button>
          </div>
        </header>
        <div v-if="historyOpen" class="history-body">
          <div v-if="!historyCount" class="history-empty">
            <icon name="clock" :size="21"/>
            <span>{{ $t('发送请求后会出现在这里') }}</span>
          </div>
          <div v-else class="history-list">
            <button v-for="h in c.history" :key="h.id" class="history-item" @click="restore(h)" :title="historyPath(h)">
              <div class="history-row1">
                <method-badge :method="h.method"/>
                <span class="history-path mono">{{ truncate(historyPath(h), 48) }}</span>
              </div>
              <div class="history-row2">
                <span v-if="h.status" class="history-status" :class="h.status < 400 ? 'ok' : 'bad'">{{ h.status }}</span>
                <span v-else class="history-status bad">ERR</span>
                <cache-badge v-if="h.cache" :cache="h.cache"/>
                <span class="muted tiny">{{ fmtRelative(h.ts) }}</span>
                <span v-if="h.duration" class="muted tiny">{{ fmtDuration(h.duration) }}</span>
              </div>
            </button>
          </div>
        </div>
      </aside>

      <div ref="mainEl" class="console-main">
        <section class="card request-card">
          <header class="request-top">
            <div class="request-line">
              <div ref="methodWrap" class="method-picker" :class="'pick-' + c.method.toLowerCase()">
                <button type="button" class="method-trigger" :class="'method-' + c.method.toLowerCase()"
                  :aria-expanded="methodOpen" aria-haspopup="listbox" @click="methodOpen = !methodOpen" @keydown="onMethodKey">
                  <span class="method-dot"></span>
                  <span class="method-label">{{ c.method }}</span>
                  <icon name="chevronDown" :size="13" class="method-caret" :class="{ open: methodOpen }"/>
                </button>
                <transition name="drop">
                  <div v-if="methodOpen" class="method-menu" role="listbox">
                    <button v-for="m in METHODS" :key="m" type="button" role="option" :aria-selected="c.method === m"
                      class="method-option" :class="{ active: c.method === m }" @click="chooseMethod(m)">
                      <span class="method-dot" :class="'method-' + m.toLowerCase()"></span>
                      <span class="method-option-label">{{ m }}</span>
                      <icon v-if="c.method === m" name="check" :size="14"/>
                    </button>
                  </div>
                </transition>
              </div>
              <input v-model="c.path" class="input url-input mono" :class="{ locked: c.templateMode }"
                :readonly="c.templateMode" placeholder="/redirect/chongqing/api/user"
                :title="c.templateMode ? $t('来自规则模板，点击下方“手动编辑”后可修改') : ''"
                spellcheck="false" @keydown="onPathKey" @blur="onPathBlur">
              <button class="btn btn-primary send-btn" :disabled="c.sending" @click="send">
                <icon :name="c.sending ? 'refresh' : 'play'" :size="15" :class="{ spin: c.sending }"/>
                {{ c.sending ? $t('发送中') : $t('发送') }}
              </button>
            </div>
            <div class="request-subline">
              <span class="url-preview mono" :title="fullURL">{{ fullURL }}</span>
              <span class="muted tiny">{{ $t('Enter 发送') }}</span>
            </div>
            <div v-if="c.templateMode" class="template-banner">
              <icon name="wand" :size="14"/>
              <span>{{ $t('规则模板') }} <strong>{{ c.templateRuleName }}</strong></span>
              <code class="mono">{{ c.templatePath }}</code>
              <div class="toolbar-spacer"></div>
              <button class="btn btn-sm btn-ghost" @click="actions.unlockConsolePath()"><icon name="edit" :size="14"/>{{ $t('手动编辑') }}</button>
            </div>
            <div v-if="!c.templateMode && state.groups.length" class="entry-hints">
              <span class="muted tiny">{{ $t('入口分组') }}</span>
              <button v-for="g in state.groups" :key="g.id" type="button" class="entry-chip"
                :class="{ active: c.path.startsWith('/redirect/' + g.slug) }" :title="$t('切换到 {path}', { path: '/redirect/' + g.slug })"
                @click="useGroupPrefix(g)">
                /redirect/{{ g.slug }}
              </button>
            </div>
          </header>

          <div class="request-toolbar">
            <div class="tabs">
              <button v-if="c.templateMode && c.pathParams.length" class="tab" :class="{ active: c.tab === 'path' }" @click="c.tab = 'path'">
                {{ $t('路径') }} <span class="tab-count">{{ c.pathParams.length }}</span>
              </button>
              <button class="tab" :class="{ active: c.tab === 'params' }" @click="c.tab = 'params'">
                {{ $t('参数') }} <span class="tab-count">{{ activeParams.length }}</span>
              </button>
              <button class="tab" :class="{ active: c.tab === 'headers' }" @click="c.tab = 'headers'">
                Headers <span class="tab-count">{{ activeHeaders.length }}</span>
              </button>
              <button class="tab" :class="{ active: c.tab === 'body' }" @click="c.tab = 'body'">
                Body <span v-if="c.bodyMode !== 'none'" class="tab-dot"></span>
              </button>
            </div>
            <div class="toolbar-spacer"></div>
            <select class="select select-sm quick-rule" v-model="quickRule" @change="fillFromRule">
              <option value="">{{ $t('从规则填充…') }}</option>
              <option v-for="r in state.rules" :key="r.id" :value="r.id">{{ $name(r.name) }}</option>
            </select>
            <button class="btn btn-sm" @click="saveAsRule" :title="$t('把当前请求保存为规则草稿')"><icon name="wand" :size="14"/>{{ $t('保存为规则') }}</button>
            <button class="btn btn-sm btn-ghost" @click="copyCurl" :title="$t('复制 cURL')"><icon name="terminal" :size="14"/>cURL</button>
          </div>

          <div class="request-tab-body">
            <template v-if="c.tab === 'path'">
              <div v-if="!c.pathParams.length" class="tab-empty">
                <span>{{ $t('当前模板没有路径变量，查询参数请到“参数”表单填写。') }}</span>
              </div>
              <div v-else class="kv-editor">
                <div class="kv-head"><span></span><span>{{ $t('路径变量') }}</span><span>{{ $t('值') }}</span><span></span></div>
                <div v-for="p in c.pathParams" :key="p.id" class="kv-row">
                  <span></span>
                  <code class="mono path-param-name">{{ '$' + '{' + p.name + '}' }}</code>
                  <input v-model="p.value" class="input mono" :class="{ 'input-missing': !p.value }" :placeholder="$t('填写 {name}', { name: p.name })" spellcheck="false">
                  <span></span>
                </div>
              </div>
              <div class="tab-foot">
                <span class="muted tiny">{{ $t('解析后的路径') }}</span>
                <code class="mono">{{ actions.resolveConsolePath(c) }}</code>
              </div>
            </template>

            <template v-else-if="c.tab === 'params'">
              <div v-if="!c.params.length" class="tab-empty">
                <span>{{ $t('还没有查询参数') }}</span>
                <button class="btn btn-sm" @click="addParam"><icon name="plus" :size="14"/>{{ $t('添加参数') }}</button>
              </div>
              <div v-else class="kv-editor">
                <div class="kv-head"><span></span><span>{{ $t('名称') }}</span><span>{{ $t('值') }}</span><span></span></div>
                <div v-for="(p, i) in c.params" :key="p.id" class="kv-row">
                  <label class="check"><input type="checkbox" v-model="p.enabled" :aria-label="$t('启用参数 {name}', { name: p.name })"></label>
                  <input v-model="p.name" class="input" placeholder="name" spellcheck="false">
                  <input v-model="p.value" class="input mono" placeholder="value" spellcheck="false">
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('删除')" @click="removeRow(c.params, i)"><icon name="close" :size="14"/></button>
                </div>
                <button class="add-row" @click="addParam"><icon name="plus" :size="14"/>{{ $t('添加参数') }}</button>
              </div>
              <div v-if="c.params.length" class="tab-foot">
                <span class="muted tiny">{{ $t('完整 URL') }}</span>
                <code class="mono">{{ fullURL }}</code>
              </div>
            </template>

            <template v-else-if="c.tab === 'headers'">
              <div v-if="!c.headers.length" class="tab-empty">
                <span>{{ $t('还没有请求头') }}</span>
                <button class="btn btn-sm" @click="addHeader"><icon name="plus" :size="14"/>{{ $t('添加 Header') }}</button>
              </div>
              <div v-else class="kv-editor">
                <div class="kv-head"><span></span><span>Header</span><span>{{ $t('值') }}</span><span></span></div>
                <div v-for="(h, i) in c.headers" :key="h.id" class="kv-row">
                  <label class="check"><input type="checkbox" v-model="h.enabled" :aria-label="$t('启用 Header {name}', { name: h.name })"></label>
                  <input v-model="h.name" class="input mono" placeholder="Header-Name" spellcheck="false">
                  <input v-model="h.value" class="input mono" placeholder="value" spellcheck="false">
                  <button class="btn btn-ghost btn-icon btn-sm" :title="$t('删除')" @click="removeRow(c.headers, i)"><icon name="close" :size="14"/></button>
                </div>
                <button class="add-row" @click="addHeader"><icon name="plus" :size="14"/>{{ $t('添加 Header') }}</button>
              </div>
            </template>

            <template v-else>
              <div v-if="bodyDisabled" class="tab-empty">
                <span>{{ $t('{method} 请求没有 Body。切换为 POST / PUT / PATCH 后即可编辑。', { method: c.method }) }}</span>
              </div>
              <template v-else>
                <div class="body-toolbar">
                  <div class="segmented">
                    <button :class="{ active: c.bodyMode === 'none' }" @click="c.bodyMode = 'none'">{{ $t('无') }}</button>
                    <button :class="{ active: c.bodyMode === 'json' }" @click="c.bodyMode = 'json'">JSON</button>
                    <button :class="{ active: c.bodyMode === 'text' }" @click="c.bodyMode = 'text'">{{ $t('文本') }}</button>
                    <button :class="{ active: c.bodyMode === 'form' }" @click="c.bodyMode = 'form'">{{ $t('表单') }}</button>
                  </div>
                  <div class="toolbar-spacer"></div>
                  <span v-if="c.bodyMode === 'json'" class="muted tiny">Content-Type: application/json</span>
                  <span v-else-if="c.bodyMode === 'text'" class="muted tiny">Content-Type: text/plain</span>
                  <span v-else-if="c.bodyMode === 'form'" class="muted tiny">Content-Type: application/x-www-form-urlencoded</span>
                  <button v-if="c.bodyMode === 'json'" class="btn btn-sm btn-ghost" @click="formatBody"><icon name="braces" :size="14"/>{{ $t('格式化') }}</button>
                </div>
                <div v-if="c.bodyMode === 'none'" class="tab-empty">
                  <span>{{ $t('当前请求不携带 Body。') }}</span>
                </div>
                <textarea v-else v-model="c.body" class="code-input" spellcheck="false"
                  :placeholder="c.bodyMode === 'json' ? '{&quot;key&quot;: &quot;value&quot;}' : $t('请求体内容…')"></textarea>
              </template>
            </template>
          </div>
        </section>

        <section ref="responseEl" class="card response-card">
          <header class="response-head">
            <div class="response-title">
              <h3>{{ $t('响应') }}</h3>
              <template v-if="c.response">
                <status-badge :status="c.response.status"/>
                <span class="muted small">{{ fmtDuration(c.response.duration) }}</span>
                <span class="muted small">{{ fmtBytes(c.response.size) }}</span>
                <cache-badge :cache="c.response.cache"/>
                <span v-if="c.response.bodyTruncated" class="badge badge-amber" :title="$t('历史记录只保存响应体的前 48KB')">{{ $t('快照已截断') }}</span>
              </template>
            </div>
            <div v-if="c.response" class="response-actions">
              <button v-if="c.response.cacheKey" class="btn btn-ghost btn-sm" :title="$t('复制缓存 Key')" @click="actions.copyToClipboard(c.response.cacheKey, $t('缓存 Key'))">
                <icon name="key" :size="14"/>Key
              </button>
              <button v-if="c.response.cacheKey" class="btn btn-ghost btn-sm" :title="$t('在缓存页查看该条目')" @click="actions.openCacheEntry(c.response.cacheKey)">
                <icon name="database" :size="14"/>{{ $t('查看缓存') }}
              </button>
              <button class="btn btn-sm btn-ghost" @click="copyResponse"><icon name="copy" :size="14"/>{{ $t('复制') }}</button>
            </div>
          </header>

          <div v-if="c.sending" class="response-loading">
            <span class="spinner"></span><span>{{ $t('等待上游响应…') }}</span>
          </div>
          <div v-else-if="c.error" class="response-error">
            <div class="alert alert-error"><icon name="alert" :size="17"/><span>{{ c.error }}</span></div>
            <p class="muted small">{{ $t('请检查服务是否在运行、路径是否命中规则，或上游地址是否可达。') }}</p>
          </div>
          <div v-else-if="!c.response" class="response-empty">
            <empty-state icon="console" :title="$t('准备发送请求')" :description="$t('填写路径与参数后点击发送。响应会显示在这里，并记录 HIT / MISS 状态。')">
              <button class="btn btn-sm btn-primary" @click="send"><icon name="play" :size="14"/>{{ $t('发送当前请求') }}</button>
            </empty-state>
          </div>
          <template v-else>
            <div class="response-toolbar">
              <div class="tabs">
                <button class="tab" :class="{ active: c.responseTab === 'body' }" @click="c.responseTab = 'body'">Body</button>
                <button class="tab" :class="{ active: c.responseTab === 'headers' }" @click="c.responseTab = 'headers'">
                  Headers <span class="tab-count">{{ responseTabCount }}</span>
                </button>
                <button class="tab" :class="{ active: c.responseTab === 'request' }" @click="c.responseTab = 'request'">{{ $t('请求') }}</button>
              </div>
              <div class="toolbar-spacer"></div>
              <template v-if="c.responseTab === 'body' && responseIsJSON">
                <button class="btn btn-sm btn-ghost" @click="c.pretty = !c.pretty"><icon name="braces" :size="14"/>{{ c.pretty ? $t('原始') : $t('美化') }}</button>
              </template>
              <span v-if="c.response.contentType" class="muted tiny">{{ c.response.contentType }}</span>
            </div>
            <div class="response-body">
              <json-block v-if="c.responseTab === 'body'" :text="prettyBody" :content-type="c.response.contentType" :empty-text="$t('（响应体为空）')" :pretty="false"/>
              <div v-else-if="c.responseTab === 'headers'" class="table-wrap">
                <table class="table kv-table">
                  <thead><tr><th>Header</th><th>{{ $t('值') }}</th></tr></thead>
                  <tbody>
                    <tr v-for="h in responseHeaders" :key="h[0]">
                      <td class="mono">{{ h[0] }}</td><td class="mono wrap">{{ h[1] }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <div v-else class="request-preview">
                <div class="preview-line">
                  <method-badge :method="c.requestPreview?.method || c.method"/>
                  <code class="mono">{{ c.requestPreview?.url }}</code>
                </div>
                <div class="preview-block">
                  <h4>{{ $t('请求 Headers') }}</h4>
                  <table v-if="requestHeaderRows.length" class="table kv-table">
                    <tbody><tr v-for="h in requestHeaderRows" :key="h[0]"><td class="mono">{{ h[0] }}</td><td class="mono wrap">{{ h[1] }}</td></tr></tbody>
                  </table>
                  <p v-else class="muted small">{{ $t('没有额外请求头') }}</p>
                </div>
                <div v-if="c.requestPreview?.body" class="preview-block">
                  <h4>{{ $t('请求 Body') }}</h4>
                  <json-block :text="c.requestPreview.body" :empty-text="$t('（无 Body）')"/>
                </div>
              </div>
            </div>
          </template>
        </section>
      </div>
    </div>
  </div>`,
};
