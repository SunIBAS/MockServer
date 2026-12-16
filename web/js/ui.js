import { cacheMeta, methodClass, statusClass, highlightJSON, isJSON, prettyJSON, fmtBytes } from './utils.js';
import { state, actions } from './store.js';
import { t } from './i18n.js';

const { computed, onMounted, onBeforeUnmount, watch } = window.Vue;

export const CacheBadge = {
  name: 'CacheBadge',
  props: {
    cache: { type: String, default: '' },
    dot: { type: Boolean, default: true },
  },
  computed: {
    meta() { return cacheMeta(this.cache); },
  },
  template: `<span class="cache-badge" :class="'cache-' + meta.cls" :title="meta.text">
    <span v-if="dot" class="cache-dot"></span>{{ meta.label }}</span>`,
};

export const MethodBadge = {
  name: 'MethodBadge',
  props: { method: { type: String, default: 'GET' }, block: { type: Boolean, default: false } },
  computed: { cls() { return methodClass(this.method); } },
  template: `<span class="method-badge" :class="[cls, { 'method-block': block }]">{{ method }}</span>`,
};

export const StatusBadge = {
  name: 'StatusBadge',
  props: { status: { type: [Number, String], default: 0 } },
  computed: {
    cls() { return statusClass(this.status); },
    label() { return Number(this.status) || 'ERR'; },
  },
  template: `<span class="status-badge" :class="cls">{{ label }}</span>`,
};

export const EmptyState = {
  name: 'EmptyState',
  props: {
    icon: { type: String, default: 'layers' },
    title: { type: String, default: '' },
    description: { type: String, default: '' },
  },
  template: `<div class="empty-state">
    <div class="empty-icon"><icon :name="icon" :size="26"/></div>
    <h3>{{ title || $t('暂无数据') }}</h3>
    <p v-if="description">{{ description }}</p>
    <div class="empty-actions"><slot/></div>
  </div>`,
};

export const LoadingBlock = {
  name: 'LoadingBlock',
  props: { rows: { type: Number, default: 5 } },
  template: `<div class="skeleton-list">
    <div v-for="i in rows" :key="i" class="skeleton-row">
      <span class="sk sk-dot"></span><span class="sk sk-line"></span><span class="sk sk-short"></span>
    </div>
  </div>`,
};

export const CopyButton = {
  name: 'CopyButton',
  props: {
    text: { type: [String, Number], default: '' },
    label: { type: String, default: '' },
    iconOnly: { type: Boolean, default: false },
    title: { type: String, default: '' },
  },
  setup(props) {
    const copied = window.Vue.ref(false);
    async function doCopy() {
      const ok = await actions.copyToClipboard(props.text, props.label || t('内容'));
      if (ok) {
        copied.value = true;
        setTimeout(() => { copied.value = false; }, 1400);
      }
    }
    return { copied, doCopy };
  },
  template: `<button class="btn btn-ghost" :class="iconOnly ? 'btn-icon' : 'btn-sm'" :title="title || $t('复制')" @click.stop="doCopy">
    <icon :name="copied ? 'check' : 'copy'" :size="15"/><span v-if="!iconOnly">{{ copied ? $t('已复制') : (label || $t('内容')) }}</span>
  </button>`,
};

export const JsonBlock = {
  name: 'JsonBlock',
  props: {
    text: { type: [String, Number], default: '' },
    contentType: { type: String, default: '' },
    emptyText: { type: String, default: '' },
    pretty: { type: Boolean, default: true },
    maxHeight: { type: String, default: '' },
    showLineNumbers: { type: Boolean, default: false },
  },
  computed: {
    raw() { return String(this.text ?? ''); },
    json() { return isJSON(this.raw, this.contentType); },
    body() {
      if (!this.raw) return '';
      return this.pretty && this.json ? prettyJSON(this.raw) : this.raw;
    },
    html() { return this.json ? highlightJSON(this.body) : ''; },
    style() { return this.maxHeight ? { maxHeight: this.maxHeight } : {}; },
  },
  template: `<div class="json-block" :style="style">
    <div v-if="!raw" class="json-empty">{{ emptyText || $t('（空）') }}</div>
    <pre v-else-if="json" class="code"><code v-html="html"></code></pre>
    <pre v-else class="code">{{ body }}</pre>
  </div>`,
};

export const Toasts = {
  name: 'Toasts',
  setup() {
    function dismiss(id) {
      const i = state.toasts.findIndex(t => t.id === id);
      if (i >= 0) state.toasts.splice(i, 1);
    }
    return { state, dismiss };
  },
  template: `<teleport to="body">
    <div class="toast-stack" aria-live="polite">
      <transition-group name="toast">
        <div v-for="t in state.toasts" :key="t.id" class="toast" :class="'toast-' + t.type">
          <span class="toast-icon">
            <icon :name="t.type === 'error' ? 'xCircle' : t.type === 'warning' ? 'alert' : t.type === 'info' ? 'info' : 'checkCircle'" :size="17"/>
          </span>
          <span class="toast-msg">{{ t.message }}</span>
          <button class="toast-close" @click="dismiss(t.id)" :aria-label="$t('关闭')"><icon name="close" :size="14"/></button>
        </div>
      </transition-group>
    </div>
  </teleport>`,
};

export const ConfirmDialog = {
  name: 'ConfirmDialog',
  props: { data: { type: Object, required: true } },
  emits: ['close'],
  setup(props, { emit }) {
    function onKey(e) {
      if (e.key === 'Escape') emit('close', false);
      if (e.key === 'Enter') emit('close', true);
    }
    onMounted(() => window.addEventListener('keydown', onKey));
    onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
    return { onKey };
  },
  template: `<teleport to="body">
    <div class="modal-backdrop" @click.self="$emit('close', false)">
      <div class="modal-card" role="dialog" aria-modal="true">
        <div class="modal-icon" :class="data.danger ? 'danger' : 'accent'">
          <icon :name="data.danger ? 'alert' : 'info'" :size="22"/>
        </div>
        <div class="modal-copy">
          <h3>{{ data.title }}</h3>
          <p>{{ data.message }}</p>
        </div>
        <div class="modal-actions">
          <button class="btn" @click="$emit('close', false)">{{ data.cancelText || $t('取消') }}</button>
          <button class="btn" :class="data.danger ? 'btn-danger' : 'btn-primary'" @click="$emit('close', true)">
            {{ data.okText || $t('确认') }}
          </button>
        </div>
      </div>
    </div>
  </teleport>`,
};

export const SideDrawer = {
  name: 'SideDrawer',
  props: {
    open: { type: Boolean, default: false },
    title: { type: String, default: '' },
    subtitle: { type: String, default: '' },
    wide: { type: Boolean, default: false },
  },
  emits: ['close'],
  setup(props, { emit }) {
    function onKey(e) {
      if (props.open && e.key === 'Escape') emit('close');
    }
    onMounted(() => window.addEventListener('keydown', onKey));
    onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
    return {};
  },
  template: `<teleport to="body">
    <transition name="drawer">
      <div v-if="open" class="drawer-backdrop" @click.self="$emit('close')">
        <aside class="drawer" :class="{ 'drawer-wide': wide }" role="dialog" aria-modal="true">
          <header class="drawer-head">
            <div class="drawer-title">
              <slot name="eyebrow"></slot>
              <h2>{{ title }}</h2>
              <p v-if="subtitle">{{ subtitle }}</p>
            </div>
            <button class="btn btn-ghost btn-icon" @click="$emit('close')" :title="$t('关闭')"><icon name="close"/></button>
          </header>
          <div class="drawer-body"><slot></slot></div>
          <footer v-if="$slots.footer" class="drawer-foot"><slot name="footer"></slot></footer>
        </aside>
      </div>
    </transition>
  </teleport>`,
};

export const StatCard = {
  name: 'StatCard',
  props: {
    label: String,
    value: [String, Number],
    sub: String,
    icon: { type: String, default: 'zap' },
    tone: { type: String, default: 'accent' },
  },
  template: `<div class="stat-card card">
    <div class="stat-top">
      <span class="stat-label">{{ label }}</span>
      <span class="stat-icon" :class="'tone-' + tone"><icon :name="icon" :size="17"/></span>
    </div>
    <div class="stat-value">{{ value }}</div>
    <div class="stat-sub">{{ sub }}</div>
  </div>`,
};

export const KVGrid = {
  name: 'KVGrid',
  props: { items: { type: Array, default: () => [] } },
  template: `<dl class="kv-grid">
    <template v-for="it in items" :key="it.label">
      <dt>{{ it.label }}</dt>
      <dd :class="it.mono ? 'mono' : ''">{{ it.value ?? '—' }}</dd>
    </template>
  </dl>`,
};

export const MetricPill = {
  name: 'MetricPill',
  props: {
    label: String,
    value: [String, Number],
    tone: { type: String, default: 'neutral' },
    icon: { type: String, default: '' },
  },
  template: `<span class="metric-pill" :class="'metric-' + tone">
    <icon v-if="icon" :name="icon" :size="14"/><span class="metric-label">{{ label }}</span><strong>{{ value }}</strong>
  </span>`,
};

export const ToneDot = {
  name: 'ToneDot',
  props: { tone: { type: String, default: 'neutral' } },
  template: `<span class="tone-dot" :class="'tone-' + tone"></span>`,
};

export const ui = {
  CacheBadge, MethodBadge, StatusBadge, EmptyState, LoadingBlock, CopyButton, JsonBlock,
  Toasts, ConfirmDialog, SideDrawer, StatCard, KVGrid, MetricPill, ToneDot,
};
