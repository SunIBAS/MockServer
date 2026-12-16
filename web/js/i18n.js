/* 轻量中英文国际化：中文文案直接作为 key，英文词典见 i18n.en.js */
import EN from './i18n.en.js';

const { reactive } = window.Vue;

const LS_LANG = 'mockserver.lang.v1';

function loadLang() {
  try {
    const saved = localStorage.getItem(LS_LANG);
    if (saved === 'en' || saved === 'zh') return saved;
  } catch { /* 忽略：隐私模式下无法读取 localStorage */ }
  return 'zh';
}

export const i18n = reactive({ lang: loadLang() });

export function getLang() {
  return i18n.lang;
}

export function applyLang() {
  document.documentElement.lang = i18n.lang === 'en' ? 'en' : 'zh-CN';
}

export function setLang(lang) {
  i18n.lang = lang === 'en' ? 'en' : 'zh';
  try { localStorage.setItem(LS_LANG, i18n.lang); } catch { /* ignore */ }
  applyLang();
}

export function toggleLang() {
  setLang(i18n.lang === 'en' ? 'zh' : 'en');
}

function fill(template, params) {
  if (!params) return template;
  return String(template).replace(/\{(\w+)\}/g, (m, k) => {
    if (params[k] === undefined || params[k] === null) return m;
    return String(params[k]);
  });
}

export function t(key, params) {
  const raw = key == null ? '' : String(key);
  if (i18n.lang === 'en') {
    const entry = EN[raw];
    if (typeof entry === 'function') return entry(params || {});
    if (typeof entry === 'string') return fill(entry, params);
  }
  return fill(raw, params);
}

/* 当前语言对应的 locale（用于数字/日期格式） */
export function locale() {
  return i18n.lang === 'en' ? 'en-US' : 'zh-CN';
}
