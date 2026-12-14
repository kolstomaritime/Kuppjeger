#!/usr/bin/env python3
"""Builds rsrc_windows_amd64.syso: icon, manifest and version info for Kuppjeger.exe.
usage: make_syso.py <icon.ico> <version x.y.z> <out.syso>"""
import struct, sys

ico_path, version, out = sys.argv[1], sys.argv[2], sys.argv[3]
ver = [int(x) for x in (version.split('.') + ['0', '0', '0'])[:4]]

MANIFEST = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="Kuppjeger" version="%d.%d.%d.0" processorArchitecture="amd64"/>
  <description>Kuppjeger - FINN bargain tracker</description>
  <dependency><dependentAssembly>
    <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0"
      processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
  </dependentAssembly></dependency>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges>
    <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
  </requestedPrivileges></security></trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application>
    <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
  </application></compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
    <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true</dpiAware>
    <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">system</dpiAwareness>
  </windowsSettings></application>
</assembly>
""" % tuple(ver[:3])

# ---- icon
ico = open(ico_path, 'rb').read()
_, _, count = struct.unpack_from('<HHH', ico, 0)
icons, group_entries = [], b''
for i in range(count):
    w, h, cc, res, planes, bpp, size, off = struct.unpack_from('<BBBBHHII', ico, 6 + 16 * i)
    icons.append(ico[off:off + size])
    group_entries += struct.pack('<BBBBHHIH', w, h, cc, res, planes, bpp, size, i + 1)
group = struct.pack('<HHH', 0, 1, count) + group_entries

# ---- version info
def u16z(s): return s.encode('utf-16-le') + b'\0\0'
def pad4(b): return b + b'\0' * ((4 - len(b) % 4) % 4)
def node(key, value=b'', wtype=0, children=b'', value_len=None):
    vl = value_len if value_len is not None else len(value)
    b = struct.pack('<HHH', 0, vl, wtype) + u16z(key)
    b = pad4(b) + value
    if children:
        b = pad4(b) + children
    b = bytearray(b)
    struct.pack_into('<H', b, 0, len(b))
    return pad4(bytes(b))

def string(key, val):
    v = u16z(val)
    return node(key, v, 1, value_len=len(v) // 2)

fixed = struct.pack('<13I', 0xFEEF04BD, 0x00010000, (ver[0] << 16) | ver[1], (ver[2] << 16) | ver[3],
                    (ver[0] << 16) | ver[1], (ver[2] << 16) | ver[3], 0x3F, 0, 0x40004, 1, 0, 0, 0)
vs = '%d.%d.%d' % tuple(ver[:3])
strings = b''.join(string(k, v) for k, v in [
    ('CompanyName', 'Kuppjeger'), ('FileDescription', 'Kuppjeger'), ('FileVersion', vs),
    ('InternalName', 'Kuppjeger'), ('LegalCopyright', ''), ('OriginalFilename', 'Kuppjeger.exe'),
    ('ProductName', 'Kuppjeger - FINN bargain tracker'), ('ProductVersion', vs)])
table = node('040904b0', children=strings, wtype=1)
sfi = node('StringFileInfo', children=table, wtype=1)
var = node('Translation', struct.pack('<HH', 0x0409, 0x04B0), 0)
vfi = node('VarFileInfo', children=var, wtype=1)
version_res = node('VS_VERSION_INFO', fixed, 0, children=sfi + vfi)

# ---- resource tree: type -> id -> lang -> data
RT_ICON, RT_GROUP_ICON, RT_VERSION, RT_MANIFEST = 3, 14, 16, 24
LANG = 0x0409
res = {RT_ICON: {i + 1: d for i, d in enumerate(icons)}, RT_GROUP_ICON: {1: group},
       RT_VERSION: {1: version_res}, RT_MANIFEST: {1: MANIFEST.encode('utf-8')}}

def dir_hdr(n): return struct.pack('<IIHHHH', 0, 0, 0, 0, 0, n)

types = sorted(res)
# layout: root dir, type dirs, lang dirs, data entries, then data
root_size = 16 + 8 * len(types)
type_dirs_size = sum(16 + 8 * len(res[t]) for t in types)
leaves = [(t, i) for t in types for i in sorted(res[t])]
lang_dirs_size = len(leaves) * (16 + 8)
entries_size = len(leaves) * 16
off = 0
root_off = 0
type_off = {}
off = root_size
for t in types:
    type_off[t] = off; off += 16 + 8 * len(res[t])
lang_off = {}
for leaf in leaves:
    lang_off[leaf] = off; off += 24
entry_off = {}
for leaf in leaves:
    entry_off[leaf] = off; off += 16
data_off = {}
for leaf in leaves:
    off = (off + 7) & ~7
    data_off[leaf] = off
    off += len(res[leaf[0]][leaf[1]])
total = (off + 7) & ~7

buf = bytearray(total)
struct.pack_into('<IIHHHH', buf, root_off, 0, 0, 0, 0, 0, len(types))
for k, t in enumerate(types):
    struct.pack_into('<II', buf, root_off + 16 + 8 * k, t, 0x80000000 | type_off[t])
    ids = sorted(res[t])
    struct.pack_into('<IIHHHH', buf, type_off[t], 0, 0, 0, 0, 0, len(ids))
    for j, i in enumerate(ids):
        struct.pack_into('<II', buf, type_off[t] + 16 + 8 * j, i, 0x80000000 | lang_off[(t, i)])
relocs = []
for leaf in leaves:
    lo = lang_off[leaf]
    struct.pack_into('<IIHHHH', buf, lo, 0, 0, 0, 0, 0, 1)
    struct.pack_into('<II', buf, lo + 16, LANG, entry_off[leaf])
    data = res[leaf[0]][leaf[1]]
    eo = entry_off[leaf]
    struct.pack_into('<IIII', buf, eo, data_off[leaf], len(data), 0, 0)
    relocs.append(eo)
    buf[data_off[leaf]:data_off[leaf] + len(data)] = data

# ---- COFF object
sec_raw = 20 + 40
reloc_ptr = sec_raw + total
sym_ptr = reloc_ptr + 10 * len(relocs)
coff = struct.pack('<HHIIIHH', 0x8664, 1, 0, sym_ptr, 1, 0, 0)
sect = struct.pack('<8sIIIIIIHHI', b'.rsrc\0\0\0', 0, 0, total, sec_raw, reloc_ptr, 0, len(relocs), 0, 0x40000040)
rel = b''.join(struct.pack('<IIH', r, 0, 3) for r in relocs)  # IMAGE_REL_AMD64_ADDR32NB against symbol 0
sym = struct.pack('<8sIhHBB', b'.rsrc\0\0\0', 0, 1, 0, 3, 0)
strtab = struct.pack('<I', 4)
open(out, 'wb').write(coff + sect + bytes(buf) + rel + sym + strtab)
print('wrote', out, total, 'bytes of resources')
