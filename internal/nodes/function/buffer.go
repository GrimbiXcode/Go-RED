package function

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/dop251/goja"
)

//go:embed buffer.js
var bufferSource string

var bufferProgram = goja.MustCompile("Buffer", bufferSource, true)

// buffers is Node.js's Buffer in one runtime. It is set up when the code or
// a message first needs it, because most Function nodes never do.
type buffers struct {
	class goja.Value
	wrap  goja.Callable
}

func (c *converter) buffers() *buffers {
	if c.buffer == nil {
		c.buffer = newBuffers(c.vm)
	}
	return c.buffer
}

func newBuffers(vm *goja.Runtime) *buffers {
	program, err := vm.RunProgram(bufferProgram)
	if err != nil {
		panic(err)
	}
	setUp, _ := goja.AssertFunction(program)
	encode := vm.ToValue(func(call goja.FunctionCall) goja.Value {
		return stringOf(vm, codecOf(vm, call.Argument(1)).encode(bytesOf(call.Argument(0))))
	}).(*goja.Object)
	_ = encode.Set("known", func(name string) bool { return codecs[strings.ToLower(name)] != nil })
	_ = encode.Set("find", func(call goja.FunctionCall) goja.Value {
		at := int(max(-1, min(call.Argument(2).ToInteger(), int64(1)<<31-1)))
		return vm.ToValue(find(bytesOf(call.Argument(0)), bytesOf(call.Argument(1)), at, call.Argument(3).ToBoolean()))
	})
	// whole returns how many of the first n bytes of text make whole
	// characters.
	_ = encode.Set("whole", func(call goja.FunctionCall) goja.Value {
		data, n := bytesOf(call.Argument(0)), int(call.Argument(1).ToInteger())
		switch codecOf(vm, call.Argument(2)) {
		case codecs["utf8"]:
			for n > 0 && n < len(data) && !utf8.RuneStart(data[n]) {
				n--
			}
		case codecs["utf16le"]:
			n -= n % 2
		}
		return vm.ToValue(n)
	})
	decode := func(call goja.FunctionCall) goja.Value {
		text, ok := call.Argument(0).(goja.String)
		if !ok {
			panic(vm.NewTypeError("Buffer: text or a buffer is needed"))
		}
		return vm.ToValue(vm.NewArrayBuffer(codecOf(vm, call.Argument(1)).decode(text)))
	}
	made, err := setUp(goja.Undefined(), encode, vm.ToValue(decode))
	if err != nil {
		panic(err)
	}
	obj := made.(*goja.Object)
	wrap, _ := goja.AssertFunction(obj.Get("wrap"))
	return &buffers{class: obj.Get("Buffer"), wrap: wrap}
}

// of returns a Buffer that takes data over.
func (b *buffers) of(vm *goja.Runtime, data []byte) goja.Value {
	v, err := b.wrap(goja.Undefined(), vm.ToValue(vm.NewArrayBuffer(data)))
	if err != nil {
		panic(err)
	}
	return v
}

// bytesOf returns the memory of an ArrayBuffer or Uint8Array.
func bytesOf(v goja.Value) []byte {
	switch t := v.Export().(type) {
	case goja.ArrayBuffer:
		return t.Bytes()
	case []byte:
		return t
	}
	return nil
}

func find(data, what []byte, at int, last bool) int {
	if last {
		if at < 0 {
			return -1
		}
		return bytes.LastIndex(data[:min(len(data), at+len(what))], what)
	}
	if at > len(data) {
		return -1
	}
	i := bytes.Index(data[at:], what)
	if i < 0 {
		return -1
	}
	return at + i
}

// text is what a codec makes of bytes: UTF-8, or UTF-16 where that could
// hold no lone surrogates.
type text struct {
	utf8  string
	units []uint16
}

func stringOf(vm *goja.Runtime, t text) goja.Value {
	if t.units != nil {
		return goja.StringFromUTF16(t.units)
	}
	return vm.ToValue(t.utf8)
}

// codec is an encoding of Buffer.
type codec struct {
	encode func([]byte) text
	decode func(goja.String) []byte
}

var codecs = func() map[string]*codec {
	unicode := &codec{
		encode: func(b []byte) text { return text{utf8: strings.ToValidUTF8(string(b), "\ufffd")} },
		decode: func(s goja.String) []byte { return []byte(s.String()) },
	}
	wide := &codec{
		encode: func(b []byte) text {
			units := make([]uint16, len(b)/2)
			for i := range units {
				units[i] = binary.LittleEndian.Uint16(b[2*i:])
			}
			return text{units: units}
		},
		decode: func(s goja.String) []byte {
			out := make([]byte, 0, 2*s.Length())
			for i := range s.Length() {
				out = binary.LittleEndian.AppendUint16(out, uint16(s.CharAt(i)))
			}
			return out
		},
	}
	narrow := func(mask byte) *codec {
		return &codec{
			encode: func(b []byte) text {
				runes := make([]rune, len(b))
				for i, c := range b {
					runes[i] = rune(c & mask)
				}
				return text{utf8: string(runes)}
			},
			decode: func(s goja.String) []byte {
				out := make([]byte, s.Length())
				for i := range out {
					out[i] = byte(s.CharAt(i))
				}
				return out
			},
		}
	}
	latin := narrow(0xff)
	sextets := func(e *base64.Encoding) *codec {
		return &codec{
			encode: func(b []byte) text { return text{utf8: e.EncodeToString(b)} },
			decode: func(s goja.String) []byte { return decodeBase64(s.String()) },
		}
	}
	return map[string]*codec{
		"utf8": unicode, "utf-8": unicode,
		"utf16le": wide, "utf-16le": wide, "ucs2": wide, "ucs-2": wide,
		"latin1": latin, "binary": latin, "ascii": narrow(0x7f),
		"base64": sextets(base64.StdEncoding), "base64url": sextets(base64.RawURLEncoding),
		"hex": {
			encode: func(b []byte) text { return text{utf8: hex.EncodeToString(b)} },
			decode: func(s goja.String) []byte {
				out, _ := hex.DecodeString(s.String()) // up to the first character that is none
				return out
			},
		},
	}
}()

func codecOf(vm *goja.Runtime, name goja.Value) *codec {
	if goja.IsUndefined(name) || goja.IsNull(name) {
		return codecs["utf8"]
	}
	c := codecs[strings.ToLower(name.String())]
	if c == nil {
		panic(vm.NewTypeError("Buffer: unknown encoding %s", name.String()))
	}
	return c
}

// decodeBase64 reads both alphabets, with or without padding, and skips
// what belongs to neither, as Node.js does.
func decodeBase64(s string) []byte {
	s, _, _ = strings.Cut(s, "=")
	clean := make([]byte, 0, len(s))
	for _, c := range []byte(s) {
		switch {
		case c == '-':
			c = '+'
		case c == '_':
			c = '/'
		case c != '+' && c != '/' && (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z'):
			continue
		}
		clean = append(clean, c)
	}
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(string(clean))
	return out
}

// installBuffer defines the global Buffer; it is made on the first use.
func (n *Node) installBuffer() {
	vm, global := n.vm, n.vm.GlobalObject()
	define := func(v goja.Value) {
		_ = global.DefineDataProperty("Buffer", v, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	}
	_ = global.DefineAccessorProperty("Buffer", vm.ToValue(func(goja.FunctionCall) goja.Value {
		class := n.conv.buffers().class
		define(class)
		return class
	}), vm.ToValue(func(call goja.FunctionCall) goja.Value {
		define(call.Argument(0))
		return goja.Undefined()
	}), goja.FLAG_TRUE, goja.FLAG_FALSE)
}
