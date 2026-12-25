// Node.js's Buffer, as far as flows need it: a Uint8Array with encodings,
// numbers of either byte order and searching. encode and decode are Go
// functions; encode(bytes, encoding) returns text, decode(text, encoding) an
// ArrayBuffer.
(function (encode, decode) {
  'use strict';

  const own = (array) => Object.setPrototypeOf(array, Buffer.prototype);
  const view = (b) => new DataView(b.buffer, b.byteOffset, b.byteLength);
  const isBytes = (v) => v instanceof Uint8Array;

  function size(n) {
    if (typeof n !== 'number' || !(n >= 0) || n > 0x7fffffff) throw new RangeError('Buffer: ' + String(n) + ' is not a size');
    return n;
  }

  function Buffer(value, encodingOrOffset, length) {
    return typeof value === 'number' ? Buffer.alloc(value) : Buffer.from(value, encodingOrOffset, length);
  }
  Object.setPrototypeOf(Buffer, Uint8Array);
  Buffer.prototype = Object.create(Uint8Array.prototype, { constructor: { value: Buffer, writable: true, configurable: true } });
  // map, filter and the like return plain bytes otherwise, or call Buffer
  // with a length.
  Object.defineProperty(Buffer, Symbol.species, { get: () => Uint8Array });

  Buffer.from = function (value, encodingOrOffset, length) {
    if (typeof value === 'string') return own(new Uint8Array(decode(value, encodingOrOffset)));
    if (value instanceof ArrayBuffer) return own(new Uint8Array(value, encodingOrOffset, length));
    if (value !== null && typeof value === 'object') {
      if (value.type === 'Buffer' && Array.isArray(value.data)) value = value.data;
      if (value instanceof String) return Buffer.from(String(value), encodingOrOffset);
      if (typeof value.length === 'number') return own(Uint8Array.from(value));
    }
    throw new TypeError('Buffer.from: text, an array, a buffer or an ArrayBuffer is needed');
  };
  Buffer.alloc = function (n, fill, encoding) {
    const b = own(new Uint8Array(size(n)));
    return fill === undefined ? b : b.fill(fill, encoding);
  };
  Buffer.allocUnsafe = Buffer.allocUnsafeSlow = (n) => Buffer.alloc(n);
  Buffer.isBuffer = (v) => v instanceof Buffer;
  Buffer.isEncoding = (name) => typeof name === 'string' && encode.known(name);
  Buffer.byteLength = (v, encoding) => (typeof v === 'string' ? decode(v, encoding).byteLength : v.byteLength);
  Buffer.compare = (a, b) => Buffer.prototype.compare.call(a, b);
  Buffer.concat = function (list, total) {
    if (!Array.isArray(list)) throw new TypeError('Buffer.concat: an array of buffers is needed');
    if (total === undefined) total = list.reduce((sum, b) => sum + b.length, 0);
    const out = Buffer.alloc(total);
    let at = 0;
    for (const b of list) {
      if (!isBytes(b)) throw new TypeError('Buffer.concat: an array of buffers is needed');
      const part = b.length > total - at ? b.subarray(0, total - at) : b;
      out.set(part, at);
      at += part.length;
    }
    return out;
  };

  const methods = {
    toString(encoding, start, end) {
      return encode(start === undefined && end === undefined ? this : this.subarray(start || 0, end), encoding);
    },
    toJSON() {
      return { type: 'Buffer', data: Array.from(this) };
    },
    equals(other) {
      if (!isBytes(other)) throw new TypeError('Buffer.equals: a buffer is needed');
      return this.length === other.length && this.compare(other) === 0;
    },
    compare(other) {
      if (!isBytes(other)) throw new TypeError('Buffer.compare: a buffer is needed');
      const n = Math.min(this.length, other.length);
      for (let i = 0; i < n; i++) if (this[i] !== other[i]) return this[i] < other[i] ? -1 : 1;
      return Math.sign(this.length - other.length);
    },
    // Like in Node.js a slice shares its memory with the buffer.
    subarray(start, end) {
      return own(Uint8Array.prototype.subarray.call(this, start, end));
    },
    slice(start, end) {
      return this.subarray(start, end);
    },
    copy(target, targetStart = 0, start = 0, end = this.length) {
      const part = this.subarray(start, Math.min(end, start + Math.max(0, target.length - targetStart)));
      target.set(part, targetStart);
      return part.length;
    },
    write(text, offset, length, encoding) {
      if (typeof offset === 'string') [encoding, offset, length] = [offset, 0, undefined];
      else if (typeof length === 'string') [encoding, length] = [length, undefined];
      offset = offset || 0;
      const room = Math.min(length === undefined ? Infinity : length, this.length - offset);
      let bytes = new Uint8Array(decode(text, encoding));
      if (bytes.length > room) bytes = bytes.subarray(0, encode.whole(bytes, Math.max(0, room), encoding));
      this.set(bytes, offset);
      return bytes.length;
    },
    fill(value, start, end, encoding) {
      if (typeof start === 'string') [encoding, start] = [start, undefined];
      else if (typeof end === 'string') [encoding, end] = [end, undefined];
      start = start === undefined ? 0 : start;
      end = end === undefined ? this.length : end;
      const pattern = typeof value === 'string' ? new Uint8Array(decode(value, encoding)) : value;
      if (!isBytes(pattern)) Uint8Array.prototype.fill.call(this, value, start, end);
      else if (pattern.length < 2) Uint8Array.prototype.fill.call(this, pattern[0] || 0, start, end);
      else for (let i = start; i < end; i++) this[i] = pattern[(i - start) % pattern.length];
      return this;
    },
    indexOf(value, from, encoding) {
      if (typeof from === 'string') [encoding, from] = [from, 0];
      if (typeof value === 'number') return Uint8Array.prototype.indexOf.call(this, value & 255, from);
      const at = from === undefined ? 0 : from < 0 ? Math.max(0, this.length + from) : from;
      return encode.find(this, isBytes(value) ? value : decode(value, encoding), at, false);
    },
    lastIndexOf(value, from, encoding) {
      if (typeof from === 'string') [encoding, from] = [from, undefined];
      const at = from === undefined ? this.length : from < 0 ? this.length + from : from;
      return encode.find(this, typeof value === 'number' ? Uint8Array.of(value) : isBytes(value) ? value : decode(value, encoding), at, true);
    },
    includes(value, from, encoding) {
      return this.indexOf(value, from, encoding) !== -1;
    },
    readUIntBE(offset, n) {
      return integer(this, offset, n, false);
    },
    readUIntLE(offset, n) {
      return integer(this, offset, n, true);
    },
    readIntBE(offset, n) {
      return signed(integer(this, offset, n, false), n);
    },
    readIntLE(offset, n) {
      return signed(integer(this, offset, n, true), n);
    },
    writeUIntBE(value, offset, n) {
      return putInteger(this, value, offset, n, false, 0, 2 ** (8 * n) - 1);
    },
    writeUIntLE(value, offset, n) {
      return putInteger(this, value, offset, n, true, 0, 2 ** (8 * n) - 1);
    },
    writeIntBE(value, offset, n) {
      return putInteger(this, value, offset, n, false, -(2 ** (8 * n - 1)), 2 ** (8 * n - 1) - 1);
    },
    writeIntLE(value, offset, n) {
      return putInteger(this, value, offset, n, true, -(2 ** (8 * n - 1)), 2 ** (8 * n - 1) - 1);
    },
  };

  function check(b, offset, n) {
    if (!Number.isInteger(offset) || offset < 0 || offset + n > b.length) {
      throw new RangeError('Buffer: ' + n + ' bytes at ' + String(offset) + ' are outside of the ' + b.length + ' bytes');
    }
  }
  function width(n) {
    if (!Number.isInteger(n) || n < 1 || n > 6) throw new RangeError('Buffer: an integer has 1 to 6 bytes');
  }
  function integer(b, offset, n, little) {
    width(n);
    check(b, offset, n);
    let v = 0;
    for (let i = 0; i < n; i++) v = v * 256 + b[little ? offset + n - 1 - i : offset + i];
    return v;
  }
  const signed = (v, n) => (v >= 2 ** (8 * n - 1) ? v - 2 ** (8 * n) : v);
  function inRange(value, min, max) {
    if (!(value >= min && value <= max)) throw new RangeError('Buffer: ' + String(value) + ' is not between ' + min + ' and ' + max);
  }
  function putInteger(b, value, offset, n, little, min, max) {
    width(n);
    value = Number(value);
    inRange(value, min, max);
    check(b, offset, n);
    value = Math.trunc(value);
    if (value < 0) value += 2 ** (8 * n);
    for (let i = 0; i < n; i++) {
      b[little ? offset + i : offset + n - 1 - i] = value % 256;
      value = Math.floor(value / 256);
    }
    return offset + n;
  }

  // The methods of a fixed width: [name, getter and setter of DataView, bytes, smallest, largest].
  const kinds = [
    ['Int8', 'Int8', 1, -128, 127],
    ['UInt8', 'Uint8', 1, 0, 255],
    ['Int16', 'Int16', 2, -32768, 32767],
    ['UInt16', 'Uint16', 2, 0, 65535],
    ['Int32', 'Int32', 4, -2147483648, 2147483647],
    ['UInt32', 'Uint32', 4, 0, 4294967295],
    ['Float', 'Float32', 4],
    ['Double', 'Float64', 8],
    ['BigInt64', 'BigInt64', 8, -(2n ** 63n), 2n ** 63n - 1n],
    ['BigUInt64', 'BigUint64', 8, 0n, 2n ** 64n - 1n],
  ];
  for (const [name, type, bytes, min, max] of kinds) {
    for (const order of bytes === 1 ? [''] : ['BE', 'LE']) {
      const little = order === 'LE';
      methods['read' + name + order] = function (offset = 0) {
        check(this, offset, bytes);
        return view(this)['get' + type](offset, little);
      };
      methods['write' + name + order] = function (value, offset = 0) {
        if (min !== undefined) {
          if (typeof min === 'number') value = Number(value);
          else if (typeof value !== 'bigint') throw new TypeError('Buffer: a BigInt such as 5n is needed');
          inRange(value, min, max);
        }
        check(this, offset, bytes);
        view(this)['set' + type](offset, value, little);
        return offset + bytes;
      };
    }
  }
  for (const n of [2, 4, 8]) {
    methods['swap' + n * 8] = function () {
      if (this.length % n) throw new RangeError('Buffer: the size is no multiple of ' + n * 8 + ' bits');
      for (let i = 0; i < this.length; i += n) this.subarray(i, i + n).reverse();
      return this;
    };
  }
  for (const name of Object.keys(methods)) {
    // Node.js knows readUint8 as well as readUInt8.
    for (const alias of new Set([name, name.replace('UInt', 'Uint')])) {
      Object.defineProperty(Buffer.prototype, alias, { value: methods[name], writable: true, configurable: true });
    }
  }
  return { Buffer, wrap: (buffer) => own(new Uint8Array(buffer)) };
});
