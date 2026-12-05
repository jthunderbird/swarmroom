package winres

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"sort"
)

// Machine types of the COFF object, for the linker to know which build it belongs to.
const (
	MachineAMD64 = 0x8664
	MachineARM64 = 0xAA64
)

type icon struct {
	size int
	data []byte // a DIB, or a PNG for 256
}

func iconFrames(src []byte) ([]icon, error) {
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	img = Fit(img)
	var out []icon
	// the sizes Windows asks for at 100% to 200% scaling (taskbar 24 to 48, Explorer up to 256)
	for _, n := range []int{16, 20, 24, 32, 40, 48, 64, 96, 128} {
		out = append(out, icon{n, dib(scale(img, n), n)})
	}
	var p bytes.Buffer
	if err := png.Encode(&p, scale(img, 256)); err != nil {
		return nil, err
	}
	return append(out, icon{256, p.Bytes()}), nil
}

// Object builds a COFF object file with one .rsrc section holding the program's icon (an
// RT_GROUP_ICON and its RT_ICON images). Go links *_windows_<arch>.syso files into the exe, so
// this is what gives swarmroom.exe its icon in Explorer, the taskbar and the title bar.
func Object(png []byte, machine uint16) ([]byte, error) {
	icons, err := iconFrames(png)
	if err != nil {
		return nil, err
	}
	// the resource tree: type -> id -> language -> data entry
	type leaf struct {
		data []byte
	}
	const (
		rtIcon      = 3
		rtGroupIcon = 14
		lang        = 0x0409
	)
	var group bytes.Buffer
	binary.Write(&group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(icons))})
	for i, ic := range icons {
		w := byte(ic.size)
		if ic.size >= 256 {
			w = 0
		}
		group.Write([]byte{w, w, 0, 0})
		binary.Write(&group, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&group, binary.LittleEndian, uint32(len(ic.data)))
		binary.Write(&group, binary.LittleEndian, uint16(i+1))
	}
	type entry struct {
		typ, id int
		data    []byte
	}
	var es []entry
	for i, ic := range icons {
		es = append(es, entry{rtIcon, i + 1, ic.data})
	}
	es = append(es, entry{rtGroupIcon, 1, group.Bytes()})
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].typ != es[j].typ {
			return es[i].typ < es[j].typ
		}
		return es[i].id < es[j].id
	})
	// layout: root dir, then per type a dir, per id a dir, then data entries, then data
	var types []int
	byType := map[int][]entry{}
	for _, e := range es {
		if _, ok := byType[e.typ]; !ok {
			types = append(types, e.typ)
		}
		byType[e.typ] = append(byType[e.typ], e)
	}
	const dirHdr, ent, dataEnt = 16, 8, 16
	size := func(n int) int { return dirHdr + n*ent }
	off := size(len(types))
	typeOff := map[int]int{}
	for _, t := range types {
		typeOff[t] = off
		off += size(len(byType[t]))
	}
	idOff := map[[2]int]int{}
	for _, t := range types {
		for _, e := range byType[t] {
			idOff[[2]int{t, e.id}] = off
			off += size(1)
		}
	}
	dataEntOff := map[[2]int]int{}
	for _, t := range types {
		for _, e := range byType[t] {
			dataEntOff[[2]int{t, e.id}] = off
			off += dataEnt
		}
	}
	dataOff := map[[2]int]int{}
	for _, t := range types {
		for _, e := range byType[t] {
			off = (off + 3) &^ 3
			dataOff[[2]int{t, e.id}] = off
			off += len(e.data)
		}
	}
	total := (off + 3) &^ 3
	raw := make([]byte, total)
	put32 := func(at int, v uint32) { binary.LittleEndian.PutUint32(raw[at:], v) }
	put16 := func(at int, v uint16) { binary.LittleEndian.PutUint16(raw[at:], v) }
	dir := func(at, n int) { put16(at+14, uint16(n)) } // number of ID entries; names none
	dir(0, len(types))
	for i, t := range types {
		at := dirHdr + i*ent
		put32(at, uint32(t))
		put32(at+4, 0x80000000|uint32(typeOff[t]))
		dir(typeOff[t], len(byType[t]))
		for j, e := range byType[t] {
			a := typeOff[t] + dirHdr + j*ent
			put32(a, uint32(e.id))
			k := [2]int{t, e.id}
			put32(a+4, 0x80000000|uint32(idOff[k]))
			dir(idOff[k], 1)
			put32(idOff[k]+dirHdr, lang)
			put32(idOff[k]+dirHdr+4, uint32(dataEntOff[k]))
			// the data entry: RVA (relocated), size, code page, reserved
			put32(dataEntOff[k]+4, uint32(len(e.data)))
			copy(raw[dataOff[k]:], e.data)
		}
	}
	// one relocation per data entry: its RVA is the data's offset in the section, plus where the
	// linker puts the section
	var relocs []int
	for _, t := range types {
		for _, e := range byType[t] {
			k := [2]int{t, e.id}
			put32(dataEntOff[k], uint32(dataOff[k]))
			relocs = append(relocs, dataEntOff[k])
		}
	}
	relType := uint16(3) // IMAGE_REL_AMD64_ADDR32NB
	if machine == MachineARM64 {
		relType = 2 // IMAGE_REL_ARM64_ADDR32NB
	}
	var b bytes.Buffer
	const fileHdr, secHdr = 20, 40
	rawOff := fileHdr + secHdr
	relOff := rawOff + total
	symOff := relOff + 10*len(relocs)
	binary.Write(&b, binary.LittleEndian, struct {
		Machine, Sections uint16
		Time, SymPtr, Sym uint32
		OptSize, Chars    uint16
	}{machine, 1, 0, uint32(symOff), 1, 0, 0})
	name := [8]byte{'.', 'r', 's', 'r', 'c'}
	binary.Write(&b, binary.LittleEndian, struct {
		Name                  [8]byte
		VSize, VAddr, RawSize uint32
		RawPtr, RelPtr, LnPtr uint32
		NReloc, NLn           uint16
		Chars                 uint32
	}{name, 0, 0, uint32(total), uint32(rawOff), uint32(relOff), 0, uint16(len(relocs)), 0, 0x40000040})
	b.Write(raw)
	for _, r := range relocs {
		binary.Write(&b, binary.LittleEndian, struct {
			Addr, Sym uint32
			Type      uint16
		}{uint32(r), 0, relType})
	}
	// the one symbol the relocations point at: the section itself
	binary.Write(&b, binary.LittleEndian, struct {
		Name       [8]byte
		Value      uint32
		Section    int16
		Type       uint16
		Class, Aux uint8
	}{name, 0, 1, 0, 3, 0})
	binary.Write(&b, binary.LittleEndian, uint32(4)) // empty string table
	return b.Bytes(), nil
}
