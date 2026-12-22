// Runs Node-RED contrib nodes for Go-RED, as an extension
// (docs/EXTENSIONS.md). Prototype: it offers the part of Node-RED's runtime
// API that most contrib nodes use, not all of it.
//
//   node host.js <dir> <module> [<module> ...]
//
// <dir> is where the modules were installed with npm (it holds
// node_modules). No dependencies.
'use strict';

const { EventEmitter } = require('node:events');
const { createRequire } = require('node:module');
const { Console } = require('node:console');
const crypto = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// Standard output is the protocol's; what nodes print goes to the log.
const emit = (message) => process.stdout.write(JSON.stringify(message) + '\n');
globalThis.console = new Console(process.stderr, process.stderr);

const [dir, ...modules] = process.argv.slice(2);
if (!dir || modules.length === 0) {
  console.error('usage: node host.js <dir> <module> [<module> ...]');
  process.exit(2);
}

// ------------------------------------------------------------- wire values

function toWire(value, seen = new Set()) {
  if (value === null || typeof value !== 'object') {
    return typeof value === 'function' || typeof value === 'symbol' ? undefined : typeof value === 'bigint' ? value.toString() : value;
  }
  if (ArrayBuffer.isView(value)) {
    return { $buffer: Buffer.from(value.buffer, value.byteOffset, value.byteLength).toString('base64') };
  }
  if (typeof value.toJSON === 'function') return value.toJSON();
  if (seen.has(value)) throw new Error('message holds a circular reference');
  seen.add(value);
  const out = Array.isArray(value) ? value.map((v) => toWire(v, seen)) : Object.fromEntries(Object.entries(value).map(([k, v]) => [k, toWire(v, seen)]));
  seen.delete(value);
  return out;
}

function fromWire(value) {
  if (value === null || typeof value !== 'object') return value;
  if (Array.isArray(value)) return value.map(fromWire);
  if (typeof value.$buffer === 'string' && Object.keys(value).length === 1) return Buffer.from(value.$buffer, 'base64');
  for (const k of Object.keys(value)) value[k] = fromWire(value[k]);
  return value;
}

// ---------------------------------------------------------- editor side

/** Accepts any use, for the browser globals a node's HTML may touch. */
const anything = new Proxy(function () {}, {
  get: (_t, key) => (key === Symbol.toPrimitive ? () => '' : anything),
  apply: () => anything,
  construct: () => anything,
  set: () => true,
});

/** Type definitions (RED.nodes.registerType in the browser) and help texts of a node's HTML file. */
function readDefinitions(file) {
  const definitions = {};
  const help = {};
  if (!fs.existsSync(file)) return { definitions, help };
  const html = fs.readFileSync(file, 'utf8');
  for (const [, attributes, body] of html.matchAll(/<script([^>]*)>([\s\S]*?)<\/script>/gi)) {
    const helpName = /data-help-name\s*=\s*["']([^"']+)["']/i.exec(attributes);
    if (helpName) {
      help[helpName[1]] = body.trim();
      continue;
    }
    const type = /type\s*=\s*["']([^"']+)["']/i.exec(attributes);
    if (type && !/javascript|module/i.test(type[1])) continue;
    const nodes = new Proxy({ registerType: (name, def) => (definitions[name] = def) }, { get: (t, k) => t[k] || anything });
    const RED = new Proxy({ nodes, validators: anything, _: (key) => key }, { get: (t, k) => t[k] || anything });
    const sandbox = { RED, $: anything, jQuery: anything, document: anything, navigator: anything, console, setTimeout: () => 0 };
    sandbox.window = sandbox;
    try {
      vm.runInNewContext(body, sandbox, { filename: file, timeout: 5000 });
    } catch (err) {
      console.error(`${file}: ${err.message}`);
    }
  }
  return { definitions, help };
}

/** Go-RED node metadata from a Node-RED type definition. */
function metadata(type, def, help, credentials) {
  const properties = {};
  let order = 0;
  const add = (name, property) => {
    properties[name] = { type: 'string', label: name, widget: 'text', order: ++order, ...property };
  };
  for (const [name, d] of Object.entries(def.defaults || {})) {
    if (name === 'name') continue;
    const value = d.value;
    if (typeof d.type === 'string') add(name, { widget: 'nodeSelect', nodeTypes: [d.type.replace('[]', '')], default: '' });
    else if (typeof value === 'boolean') add(name, { type: 'boolean', widget: 'boolean', default: value });
    else if (Array.isArray(value)) add(name, { type: 'array', widget: 'json', default: value });
    else if (value && typeof value === 'object') add(name, { type: 'object', widget: 'json', default: value });
    // Numbers too: Node-RED's editor stores what an input field holds, text.
    else add(name, { default: value === undefined || value === null ? '' : String(value) });
  }
  for (const [name, c] of Object.entries(credentials || {})) {
    add(name, c.type === 'password' ? { widget: 'credential' } : { default: '' });
  }
  const config = def.category === 'config';
  const ports = (n) => (config ? [] : Array.from({ length: n || 0 }, (_, i) => ({ name: String(i + 1) })));
  return {
    type,
    name: typeof def.paletteLabel === 'string' ? def.paletteLabel : type,
    description: `Node-RED node ${type}`,
    category: String(def.category || 'custom').replace(/-(input|output|function)$/, ''),
    color: typeof def.color === 'string' ? def.color : undefined,
    icon: 'puzzle',
    inputs: ports(Math.min(def.inputs || 0, 1)),
    outputs: ports(def.outputs),
    configSchema: { properties },
    help: help || `Node-RED node \`${type}\`.`,
  };
}

// --------------------------------------------------------- runtime side

const types = new Map(); // type → {constructor, credentials, defaults}
const instances = new Map(); // instance number → instance
const contexts = new Map();

function context(key) {
  if (!contexts.has(key)) {
    const values = {};
    contexts.set(key, {
      get(name, store, callback) {
        const cb = typeof store === 'function' ? store : callback;
        const value = Array.isArray(name) ? name.map((n) => util.getObjectProperty(values, n)) : util.getObjectProperty(values, name);
        return cb ? cb(null, value) : value;
      },
      set(name, value, store, callback) {
        const cb = typeof store === 'function' ? store : callback;
        util.setObjectProperty(values, name, value, true);
        if (cb) cb(null);
      },
      keys(store, callback) {
        const cb = typeof store === 'function' ? store : callback;
        return cb ? cb(null, Object.keys(values)) : Object.keys(values);
      },
    });
  }
  return contexts.get(key);
}

const parts = (expression) => String(expression).replace(/\[\s*(?:"([^"]*)"|'([^']*)'|(\d+))\s*\]/g, (_m, a, b, c) => '.' + (a ?? b ?? c)).split('.').filter((p) => p !== '');

const unsafeKeys = new Set(['__proto__', 'constructor', 'prototype']);

const util = {
  generateId: () => crypto.randomBytes(8).toString('hex'),
  cloneMessage: (msg) => {
    const { req, res, ...rest } = msg;
    const copy = structuredClone(rest);
    if (req) copy.req = req;
    if (res) copy.res = res;
    return copy;
  },
  ensureString: (v) => (Buffer.isBuffer(v) ? v.toString() : typeof v === 'object' ? JSON.stringify(v) : String(v)),
  ensureBuffer: (v) => (Buffer.isBuffer(v) ? v : Buffer.from(typeof v === 'object' ? JSON.stringify(v) : String(v))),
  compareObjects: (a, b) => require('node:util').isDeepStrictEqual(a, b),
  normalisePropertyExpression: parts,
  parseContextStore: (key) => {
    const m = /^#:\((\S+?)\)::(.*)$/.exec(key);
    return m ? { store: m[1], key: m[2] } : { key };
  },
  getObjectProperty: (object, expression) => parts(expression).reduce((v, p) => (v === undefined || v === null ? undefined : v[p]), object),
  setObjectProperty: (object, expression, value, create = true) => {
    const keys = parts(expression);
    if (keys.length === 0 || keys.some((k) => unsafeKeys.has(k))) return false;
    const last = keys.pop();
    let target = object;
    for (const key of keys) {
      if (target[key] === undefined || target[key] === null || typeof target[key] !== 'object') {
        if (!create) return false;
        target[key] = {};
      }
      target = target[key];
    }
    if (value === undefined) delete target[last];
    else target[last] = value;
    return true;
  },
  getMessageProperty: (msg, expression) => util.getObjectProperty(msg, String(expression).replace(/^msg\./, '')),
  setMessageProperty: (msg, expression, value, create) => util.setObjectProperty(msg, String(expression).replace(/^msg\./, ''), value, create),
  evaluateNodeProperty: (value, type, node, msg, callback) => {
    const evaluate = () => {
      switch (type) {
        case 'num':
          return Number(value);
        case 'bool':
          return /^true$/i.test(value);
        case 'json':
          return JSON.parse(value);
        case 're':
          return new RegExp(value);
        case 'date':
          return Date.now();
        case 'bin':
          return Buffer.from(JSON.parse(value));
        case 'env':
          return process.env[value] || '';
        case 'msg':
          return util.getMessageProperty(msg, value);
        case 'flow':
        case 'global':
          return node.context()[type].get(util.parseContextStore(value).key);
        case 'str':
        case undefined:
        case '':
          return value;
        default:
          throw new Error(`property type ${type} is not supported by the Node-RED host`);
      }
    };
    if (!callback) return evaluate();
    let result;
    try {
      result = evaluate();
    } catch (err) {
      return callback(err);
    }
    callback(null, result);
  },
};

/** Node-RED's Node, the prototype behind RED.nodes.createNode. */
class Node extends EventEmitter {
  send(messages) {
    if (messages === null || messages === undefined) return;
    const list = Array.isArray(messages) ? messages : [messages];
    list.forEach((entry, port) => {
      for (const msg of Array.isArray(entry) ? entry : [entry]) {
        if (msg === null || msg === undefined) continue;
        try {
          emit({ type: 'send', node: this._instance.number, port, msg: toWire(msg) });
        } catch (err) {
          this.error(err);
        }
      }
    });
  }
  receive(msg) {
    dispatch(this, msg || {}, () => {});
  }
  status(status) {
    const s = typeof status === 'object' && status ? status : { text: String(status ?? '') };
    emit({ type: 'status', node: this._instance.number, fill: s.fill, shape: s.shape, text: s.text === undefined ? undefined : String(s.text) });
  }
  error(err, msg) {
    emit({ type: 'error', node: this._instance.number, error: errorText(err), msg: msg ? safeWire(msg) : undefined });
  }
  warn(text) {
    emit({ type: 'log', node: this._instance.number, level: 'warn', text: errorText(text) });
  }
  log(text) {
    console.log(`[${this.type}:${this.id}]`, text);
  }
  debug() {}
  trace() {}
  metric() {
    return false;
  }
  context() {
    const own = context(`node:${this.z}/${this.id}`);
    return { get: own.get, set: own.set, keys: own.keys, flow: context(`flow:${this.z}`), global: context('global') };
  }
  updateWires() {}
}

function errorText(err) {
  if (err && typeof err === 'object') return String(err.message || JSON.stringify(safeWire(err)));
  return String(err) || 'error';
}

function safeWire(value) {
  try {
    return toWire(value);
  } catch {
    return undefined;
  }
}

/** Calls the "input" handlers as Node-RED does; finish(err) once they are done. */
function dispatch(node, msg, finish) {
  const handlers = node.listeners('input');
  let open = handlers.length;
  let failure;
  if (open === 0) return finish();
  for (const handler of handlers) {
    let called = false;
    const done = (err) => {
      if (called) return;
      called = true;
      failure = failure || err;
      if (--open === 0) finish(failure);
    };
    try {
      const result = handler.call(node, msg, (m) => node.send(m), done);
      // A handler without a done parameter is done when it returns.
      if (handler.length < 3) done();
      else if (result && typeof result.catch === 'function') result.catch(done);
    } catch (err) {
      done(err || new Error('error'));
    }
  }
}

let opening = null;

const noRoutes = new Proxy(function () {}, { get: () => () => noRoutes, apply: () => undefined });
const logger = Object.fromEntries(['log', 'info', 'warn', 'error', 'debug', 'trace', 'audit', 'metric'].map((k) => [k, (...a) => k !== 'metric' && console.error(...a)]));

const RED = {
  version: () => '4.0.0',
  util,
  log: logger,
  settings: { userDir: dir, get: () => undefined, httpNodeRoot: '/', httpAdminRoot: '/' },
  events: new EventEmitter(),
  hooks: { add() {}, remove() {} },
  comms: { publish() {} },
  library: { register() {} },
  auth: { needsPermission: () => (_req, _res, next) => next() },
  httpAdmin: noRoutes,
  httpNode: noRoutes,
  _: (key) => key,
  nodes: {
    registerType(type, constructor, options) {
      if (typeof type === 'string' && typeof constructor !== 'function') return;
      if (!(constructor.prototype instanceof EventEmitter)) Object.setPrototypeOf(constructor.prototype, Node.prototype);
      types.set(type, { constructor, credentials: (options && options.credentials) || {} });
    },
    createNode(node, config) {
      EventEmitter.call(node);
      const instance = opening;
      Object.defineProperty(node, '_instance', { value: instance });
      instance.object = node;
      Object.assign(node, { id: config.id, type: config.type, z: config.z, wires: [], credentials: instance.credentials });
      if (config.name) node.name = config.name;
    },
    getNode(id) {
      const flow = opening && opening.flow;
      let found = null;
      for (const instance of instances.values()) {
        if (instance.id !== id || !instance.object) continue;
        if (!flow || instance.flow === flow) return instance.object;
        found = instance.object;
      }
      return found;
    },
    getCredentials: (id) => [...instances.values()].find((i) => i.id === id)?.credentials,
    addCredentials() {},
    eachNode(callback) {
      for (const instance of instances.values()) if (callback(instance.config) === false) return;
    },
  },
};

// ------------------------------------------------------------ instances

const CONFIG_WAIT = 2000; // how long a node waits for its config nodes

/** The config nodes of an instance that are not open yet. */
function missingConfigs(instance) {
  const open = (id) => [...instances.values()].some((i) => i.id === id && i.flow === instance.flow && i.object);
  return Object.entries(types.get(instance.type).defaults || {})
    .filter(([name, d]) => typeof d.type === 'string' && types.has(d.type) && instance.config[name] && !open(instance.config[name]))
    .map(([name]) => name);
}

/** Creates the node once its config nodes exist: "open" comes in any order. */
function construct(instance, force) {
  if (instance.object || instance.failed || !instances.has(instance.number)) return;
  if (!force && missingConfigs(instance).length > 0) return;
  clearTimeout(instance.timer);
  opening = instance;
  try {
    const { constructor } = types.get(instance.type);
    new constructor(instance.config);
    if (!instance.object) throw new Error('the node did not call RED.nodes.createNode');
  } catch (err) {
    instance.failed = errorText(err);
    emit({ type: 'error', node: instance.number, error: instance.failed });
    emit({ type: 'status', node: instance.number, fill: 'red', shape: 'ring', text: instance.failed });
  } finally {
    opening = null;
  }
  const queued = instance.queue.splice(0);
  for (const m of queued) input(instance, m);
  for (const other of [...instances.values()]) construct(other);
}

function input(instance, m) {
  const finish = (err) => emit({ type: 'done', node: m.node, seq: m.seq, error: err ? errorText(err) : undefined });
  if (instance.failed) return finish(instance.failed);
  if (!instance.object) return instance.queue.push(m);
  dispatch(instance.object, fromWire(m.msg), finish);
}

function open(m) {
  const { credentials } = types.get(m.nodeType);
  const config = { ...m.config, id: m.id, type: m.nodeType, z: m.flow, name: m.name || '' };
  const instance = { number: m.node, id: m.id, flow: m.flow, type: m.nodeType, config, credentials: {}, queue: [], object: null };
  for (const key of Object.keys(credentials)) {
    if (config[key] !== undefined && config[key] !== '') instance.credentials[key] = config[key];
    delete config[key];
  }
  instances.set(m.node, instance);
  instance.timer = setTimeout(() => construct(instance, true), CONFIG_WAIT);
  construct(instance);
}

function close(m) {
  const instance = instances.get(m.node);
  const closed = () => emit({ type: 'closed', node: m.node });
  if (!instance) return closed();
  instances.delete(m.node);
  clearTimeout(instance.timer);
  const node = instance.object;
  const waits = node
    ? node.listeners('close').map(
        (handler) =>
          new Promise((resolve) => {
            try {
              if (handler.length === 0) resolve(handler.call(node));
              else if (handler.length === 1) handler.call(node, resolve);
              else handler.call(node, false, resolve);
            } catch (err) {
              console.error(err);
              resolve();
            }
          })
      )
    : [];
  Promise.all(waits)
    .catch((err) => console.error(err))
    .then(closed);
}

// -------------------------------------------------------------- startup

function load() {
  const nodes = [];
  const requireFrom = createRequire(path.resolve(dir, 'package.json'));
  for (const module of modules) {
    try {
      const root = path.join(path.resolve(dir), 'node_modules', module);
      const pkg = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
      for (const file of Object.values(pkg['node-red']?.nodes || {})) {
        const js = path.join(root, file);
        const { definitions, help } = readDefinitions(js.replace(/\.[cm]?js$/, '.html'));
        const register = requireFrom(js);
        if (typeof register === 'function') register(RED);
        for (const [type, def] of Object.entries(definitions)) {
          const entry = types.get(type);
          if (!entry) continue;
          entry.defaults = def.defaults || {};
          entry.credentials = { ...def.credentials, ...entry.credentials };
          nodes.push(metadata(type, def, help[type], entry.credentials));
        }
      }
    } catch (err) {
      console.error(`${module} was not loaded:`, err);
    }
  }
  return nodes;
}

const handlers = {
  init: () => emit({ type: 'hello', protocol: 1, nodes: load() }),
  open,
  input: (m) => {
    const instance = instances.get(m.node);
    if (instance) input(instance, m);
    else emit({ type: 'done', node: m.node, seq: m.seq, error: 'node is closed' });
  },
  close,
};

process.on('SIGINT', () => {}); // Ctrl+C reaches the whole group; the server closes our input
process.on('uncaughtException', (err) => console.error('uncaught exception in a node:', err));
process.on('unhandledRejection', (err) => console.error('unhandled rejection in a node:', err));

require('node:readline')
  .createInterface({ input: process.stdin, crlfDelay: Infinity })
  .on('line', (line) => {
    const m = JSON.parse(line);
    if (handlers[m.type]) handlers[m.type](m);
  })
  .on('close', () => process.exit(0));
