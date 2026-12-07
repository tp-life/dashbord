export function sortObjectKeys(v) {
  if (Array.isArray(v)) return v.map(sortObjectKeys);
  if (v && typeof v === 'object') {
    const out = {};
    for (const k of Object.keys(v).sort()) out[k] = sortObjectKeys(v[k]);
    return out;
  }
  return v;
}

export function formatJSON(text, { minify = false, sortKeys = false } = {}) {
  let parsed = JSON.parse(text);
  if (sortKeys) parsed = sortObjectKeys(parsed);
  return minify ? JSON.stringify(parsed) : JSON.stringify(parsed, null, 2);
}

/** Simple JSONPath evaluator supporting $.a.b[0].c and $.items[*].name */
export function queryJSONPath(data, path) {
  const clean = String(path || '').trim().replace(/^\$\.?/, '');
  if (!clean) return data;
  const tokens = [];
  const re = /([^.[\]]+)|\[(\*|\d+)\]/g;
  let m;
  while ((m = re.exec(clean)) !== null) {
    tokens.push(m[1] !== undefined ? m[1] : m[2]);
  }
  let cur = [data];
  for (const tok of tokens) {
    const next = [];
    for (const item of cur) {
      if (item == null) continue;
      if (tok === '*') {
        if (Array.isArray(item)) next.push(...item);
        else if (typeof item === 'object') next.push(...Object.values(item));
      } else if (/^\d+$/.test(tok) && Array.isArray(item)) {
        const idx = Number(tok);
        if (idx >= 0 && idx < item.length) next.push(item[idx]);
      } else if (typeof item === 'object' && tok in item) {
        next.push(item[tok]);
      }
    }
    cur = next;
  }
  return cur.length === 1 ? cur[0] : cur;
}

// ---------------------------------------------------------------- Lightweight YAML & TOML

function parseScalar(raw) {
  const s = raw.trim();
  if (s === '' || s === 'null' || s === '~') return null;
  if (s === 'true') return true;
  if (s === 'false') return false;
  if ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
    return s.slice(1, -1);
  }
  if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
  if (s.startsWith('[') && s.endsWith(']')) {
    try { return JSON.parse(s); } catch {
      return s.slice(1, -1).split(',').map((x) => parseScalar(x)).filter((x) => x !== null && x !== '');
    }
  }
  return s;
}

export function parseYAML(text) {
  const lines = text.replace(/\r\n/g, '\n').split('\n');
  const root = {};
  const stack = [{ indent: -1, obj: root }];
  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i];
    const trimmed = raw.trim();
    if (!trimmed || trimmed.startsWith('#') || trimmed === '---') continue;
    const indent = raw.search(/\S/);
    while (stack.length > 1 && indent <= stack[stack.length - 1].indent) stack.pop();
    const parent = stack[stack.length - 1].obj;

    if (trimmed.startsWith('- ')) {
      const val = trimmed.slice(2).trim();
      if (!Array.isArray(parent)) throw new Error(`第 ${i + 1} 行：列表项缺少父级数组`);
      if (val.includes(':')) {
        const [k, ...rest] = val.split(':');
        const item = { [k.trim()]: parseScalar(rest.join(':')) };
        parent.push(item);
        stack.push({ indent: indent + 2, obj: item });
      } else {
        parent.push(parseScalar(val));
      }
      continue;
    }

    const colon = trimmed.indexOf(':');
    if (colon < 0) throw new Error(`第 ${i + 1} 行：缺少冒号分隔符`);
    const key = trimmed.slice(0, colon).trim().replace(/^["']|["']$/g, '');
    const rest = trimmed.slice(colon + 1).trim();
    if (rest === '') {
      // Peek next non-empty line to decide object vs array
      let isArr = false;
      for (let j = i + 1; j < lines.length; j++) {
        const t2 = lines[j].trim();
        if (!t2 || t2.startsWith('#')) continue;
        isArr = t2.startsWith('- ');
        break;
      }
      const child = isArr ? [] : {};
      parent[key] = child;
      stack.push({ indent, obj: child });
    } else {
      parent[key] = parseScalar(rest);
    }
  }
  return root;
}

export function dumpYAML(val, indent = 0) {
  const pad = ' '.repeat(indent);
  if (val === null || val === undefined) return 'null';
  if (typeof val === 'boolean' || typeof val === 'number') return String(val);
  if (typeof val === 'string') {
    return /[:#\n"']|^\s|\s$/.test(val) || val === '' ? JSON.stringify(val) : val;
  }
  if (Array.isArray(val)) {
    if (val.length === 0) return '[]';
    return val
      .map((item) => {
        if (item && typeof item === 'object') {
          const nested = dumpYAML(item, indent + 2).replace(/^\s+/, '');
          return `${pad}- ${nested}`;
        }
        return `${pad}- ${dumpYAML(item, indent + 2)}`;
      })
      .join('\n');
  }
  const entries = Object.entries(val);
  if (entries.length === 0) return '{}';
  return entries
    .map(([k, v]) => {
      if (v && typeof v === 'object') {
        const isEmpty = Array.isArray(v) ? v.length === 0 : Object.keys(v).length === 0;
        if (isEmpty) return `${pad}${k}: ${Array.isArray(v) ? '[]' : '{}'}`;
        return `${pad}${k}:\n${dumpYAML(v, indent + 2)}`;
      }
      return `${pad}${k}: ${dumpYAML(v, indent)}`;
    })
    .join('\n');
}

export function parseTOML(text) {
  const lines = text.replace(/\r\n/g, '\n').split('\n');
  const root = {};
  let cur = root;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].replace(/#.*$/, '').trim();
    if (!line) continue;
    if (line.startsWith('[') && line.endsWith(']')) {
      const sec = line.slice(1, -1).trim();
      cur = root;
      for (const part of sec.split('.')) {
        if (!cur[part] || typeof cur[part] !== 'object') cur[part] = {};
        cur = cur[part];
      }
      continue;
    }
    const eq = line.indexOf('=');
    if (eq < 0) throw new Error(`第 ${i + 1} 行：TOML 缺少 = 赋值符`);
    const k = line.slice(0, eq).trim().replace(/^["']|["']$/g, '');
    cur[k] = parseScalar(line.slice(eq + 1));
  }
  return root;
}

export function dumpTOML(obj, prefix = '') {
  const scalars = [];
  const tables = [];
  for (const [k, v] of Object.entries(obj || {})) {
    if (v && typeof v === 'object' && !Array.isArray(v)) {
      const sec = prefix ? `${prefix}.${k}` : k;
      tables.push(`[${sec}]\n${dumpTOML(v, sec)}`);
    } else if (Array.isArray(v)) {
      scalars.push(`${k} = ${JSON.stringify(v)}`);
    } else if (typeof v === 'string') {
      scalars.push(`${k} = ${JSON.stringify(v)}`);
    } else {
      scalars.push(`${k} = ${String(v ?? '')}`);
    }
  }
  return [...scalars, ...tables].filter(Boolean).join('\n');
}

export function convertFormat(input, from, to) {
  let obj;
  if (from === 'json') obj = JSON.parse(input);
  else if (from === 'yaml') obj = parseYAML(input);
  else if (from === 'toml') obj = parseTOML(input);
  else throw new Error(`未知输入格式: ${from}`);

  if (to === 'json') return JSON.stringify(obj, null, 2);
  if (to === 'yaml') return dumpYAML(obj);
  if (to === 'toml') return dumpTOML(obj);
  throw new Error(`未知输出格式: ${to}`);
}
