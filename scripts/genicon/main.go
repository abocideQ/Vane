// Command genicon generates Vane's brand icons (SVG, PNG, multi-size ICO)
// and the Windows x64 COFF resource (.syso) so vane-desktop.exe embeds its
// icon natively without external tools.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

const iconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256" fill="none">
  <defs>
    <linearGradient id="vane-bg" x1="20" y1="16" x2="236" y2="240" gradientUnits="userSpaceOnUse">
      <stop offset="0%" stop-color="#162447"/>
      <stop offset="52%" stop-color="#1D4ED8"/>
      <stop offset="100%" stop-color="#5B9BFF"/>
    </linearGradient>
    <linearGradient id="vane-right" x1="112" y1="192" x2="202" y2="62" gradientUnits="userSpaceOnUse">
      <stop offset="0%" stop-color="#93C5FD"/>
      <stop offset="100%" stop-color="#E0F2FE"/>
    </linearGradient>
  </defs>
  <rect x="8" y="8" width="240" height="240" rx="56" fill="url(#vane-bg)"/>
  <rect x="9.5" y="9.5" width="237" height="237" rx="54.5" stroke="#FFFFFF" stroke-opacity="0.16" stroke-width="3"/>
  <polygon points="109,195 133,164 202,62 162,62" fill="url(#vane-right)"/>
  <polygon points="60,68 100,68 133,164 109,195" fill="#FFFFFF"/>
</svg>
`

type pt struct{ x, y float64 }

var (
	// Normalized coordinates matching iconSVG (divided by 256).
	rightWing = []pt{
		{109.0 / 256, 195.0 / 256},
		{133.0 / 256, 164.0 / 256},
		{202.0 / 256, 62.0 / 256},
		{162.0 / 256, 62.0 / 256},
	}
	leftWing = []pt{
		{60.0 / 256, 68.0 / 256},
		{100.0 / 256, 68.0 / 256},
		{133.0 / 256, 164.0 / 256},
		{109.0 / 256, 195.0 / 256},
	}
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "genicon: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Generated Vane icons and Windows .syso successfully.")
}

func run() error {
	// 1. Write SVG sources.
	for _, p := range []string{
		filepath.Join("assets", "icon.svg"),
		filepath.Join("frontend", "public", "icon.svg"),
	} {
		if err := os.WriteFile(p, []byte(iconSVG), 0o644); err != nil {
			return err
		}
	}

	// 2. Render PNGs with 4x supersampling for crisp anti-aliasing at every size.
	sizes := []int{16, 32, 48, 64, 128, 256}
	pngFrames := make([][]byte, len(sizes))
	for i, sz := range sizes {
		img := renderIcon(sz)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return err
		}
		pngFrames[i] = buf.Bytes()
	}

	// 256x256 PNG for Wails, tray, Linux desktop and web favicon.
	png256 := pngFrames[len(pngFrames)-1]
	for _, p := range []string{
		filepath.Join("assets", "icon.png"),
		filepath.Join("frontend", "public", "icon.png"),
	} {
		if err := os.WriteFile(p, png256, 0o644); err != nil {
			return err
		}
	}

	// 3. Build multi-size PNG-in-ICO file.
	icoBytes := buildICO(sizes, pngFrames)
	if err := os.WriteFile(filepath.Join("assets", "icon.ico"), icoBytes, 0o644); err != nil {
		return err
	}

	// 4. Build Windows x64 COFF .syso embedding RT_ICON + RT_GROUP_ICON.
	sysoBytes := buildWindowsAMD64Syso(sizes, pngFrames)
	if err := os.WriteFile(filepath.Join("cmd", "vane-desktop", "rsrc_windows_amd64.syso"), sysoBytes, 0o644); err != nil {
		return err
	}
	return nil
}

func renderIcon(size int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	const ss = 4 // 4x4 supersampling per pixel
	inv := 1.0 / float64(size*ss)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < ss; sy++ {
				ny := (float64(y*ss+sy) + 0.5) * inv
				for sx := 0; sx < ss; sx++ {
					nx := (float64(x*ss+sx) + 0.5) * inv
					r, g, b, a := sampleIcon(nx, ny)
					rSum += r * a
					gSum += g * a
					bSum += b * a
					aSum += a
				}
			}
			aAvg := aSum / float64(ss*ss)
			if aAvg <= 0.0001 {
				out.SetNRGBA(x, y, color.NRGBA{})
				continue
			}
			rAvg := clampByte((rSum / aSum) * 255.0)
			gAvg := clampByte((gSum / aSum) * 255.0)
			bAvg := clampByte((bSum / aSum) * 255.0)
			out.SetNRGBA(x, y, color.NRGBA{R: rAvg, G: gAvg, B: bAvg, A: clampByte(aAvg * 255.0)})
		}
	}
	return out
}

func sampleIcon(x, y float64) (r, g, b, a float64) {
	// Outer rounded rect: [8/256 .. 248/256], radius 56/256.
	sdf := roundedRectSDF(x-0.5, y-0.5, 120.0/256, 120.0/256, 56.0/256)
	if sdf > 0 {
		return 0, 0, 0, 0
	}

	// Diagonal gradient background: #162447 -> #1D4ED8 -> #5B9BFF.
	t := clamp01(((x-20.0/256)*(216.0/256) + (y-16.0/256)*(224.0/256)) / ((216.0/256)*(216.0/256) + (224.0/256)*(224.0/256)))
	if t < 0.52 {
		u := t / 0.52
		r, g, b = lerpColor(0x16, 0x24, 0x47, 0x1D, 0x4E, 0xD8, u)
	} else {
		u := (t - 0.52) / 0.48
		r, g, b = lerpColor(0x1D, 0x4E, 0xD8, 0x5B, 0x9B, 0xFF, u)
	}

	// Subtle inner highlight border (3px at 256px).
	if sdf > -3.0/256 {
		r, g, b = blendOver(r, g, b, 1.0, 1.0, 1.0, 0.16)
	}

	// Right wing (ice blue gradient #93C5FD -> #E0F2FE).
	if pointInPoly(x, y, rightWing) {
		u := clamp01(((x-112.0/256)*(90.0/256) + (y-192.0/256)*(-130.0/256)) / ((90.0/256)*(90.0/256) + (130.0/256)*(130.0/256)))
		rr, rg, rb := lerpColor(0x93, 0xC5, 0xFD, 0xE0, 0xF2, 0xFE, u)
		r, g, b = rr, rg, rb
	}

	// Left wing (crisp white on top).
	if pointInPoly(x, y, leftWing) {
		r, g, b = 1.0, 1.0, 1.0
	}

	return r, g, b, 1.0
}

func roundedRectSDF(px, py, bx, by, rad float64) float64 {
	qx := math.Abs(px) - (bx - rad)
	qy := math.Abs(py) - (by - rad)
	outside := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - rad
}

func pointInPoly(x, y float64, poly []pt) bool {
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		xi, yi := poly[i].x, poly[i].y
		xj, yj := poly[j].x, poly[j].y
		if ((yi > y) != (yj > y)) && (x < (xj-xi)*(y-yi)/(yj-yi)+xi) {
			inside = !inside
		}
		j = i
	}
	return inside
}

func lerpColor(r1, g1, b1, r2, g2, b2 uint8, t float64) (float64, float64, float64) {
	return (float64(r1)*(1-t) + float64(r2)*t) / 255.0,
		(float64(g1)*(1-t) + float64(g2)*t) / 255.0,
		(float64(b1)*(1-t) + float64(b2)*t) / 255.0
}

func blendOver(br, bg, bb, fr, fg, fb, fa float64) (float64, float64, float64) {
	return br*(1-fa) + fr*fa, bg*(1-fa) + fg*fa, bb*(1-fa) + fb*fa
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

func buildICO(sizes []int, frames [][]byte) []byte {
	var buf bytes.Buffer
	// ICONDIR (6 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))

	offset := uint32(6 + 16*len(sizes))
	for i, sz := range sizes {
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)                                           // bWidth
		buf.WriteByte(dim)                                           // bHeight
		buf.WriteByte(0)                                             // bColorCount
		buf.WriteByte(0)                                             // bReserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))       // wPlanes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))      // wBitCount
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(frames[i])))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(frames[i]))
	}
	for _, f := range frames {
		buf.Write(f)
	}
	return buf.Bytes()
}

// buildGroupIconData builds the RT_GROUP_ICON (GRPICONDIR + GRPICONDIRENTRY[]) payload.
func buildGroupIconData(sizes []int, frames [][]byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))
	for i, sz := range sizes {
		dim := byte(sz)
		if sz >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)
		buf.WriteByte(dim)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(frames[i])))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(i+1)) // nID matches RT_ICON id
	}
	return buf.Bytes()
}

// buildWindowsAMD64Syso builds a standard PE/COFF x64 object file (.syso)
// containing a .rsrc section with RT_ICON (3) and RT_GROUP_ICON (14).
func buildWindowsAMD64Syso(sizes []int, frames [][]byte) []byte {
	const (
		rtIcon      = 3
		rtGroupIcon = 14
		langENUS    = 0x0409
		dirBit      = 0x80000000
	)
	groupData := buildGroupIconData(sizes, frames)
	nIcons := len(sizes)

	// Layout of .rsrc section:
	// 1. Root dir (16 + 2*8 = 32)
	// 2. Type=3 (RT_ICON) dir (16 + nIcons*8)
	// 3. Type=14 (RT_GROUP_ICON) dir (16 + 1*8 = 24)
	// 4. nIcons language dirs for RT_ICON (each 16 + 8 = 24)
	// 5. 1 language dir for RT_GROUP_ICON (24)
	// 6. (nIcons + 1) IMAGE_RESOURCE_DATA_ENTRY structs (each 16)
	// 7. Aligned raw data blobs (each 4-byte aligned)
	offRoot := uint32(0)
	offTypeIcon := offRoot + 16 + 2*8
	offTypeGroup := offTypeIcon + 16 + uint32(nIcons)*8
	offLangIcons := make([]uint32, nIcons)
	cur := offTypeGroup + 16 + 8
	for i := 0; i < nIcons; i++ {
		offLangIcons[i] = cur
		cur += 24
	}
	offLangGroup := cur
	cur += 24

	offDataEntries := make([]uint32, nIcons+1)
	for i := 0; i < nIcons+1; i++ {
		offDataEntries[i] = cur
		cur += 16
	}

	align4 := func(v uint32) uint32 { return (v + 3) &^ 3 }
	blobs := append(append([][]byte(nil), frames...), groupData)
	offBlobs := make([]uint32, len(blobs))
	for i, b := range blobs {
		cur = align4(cur)
		offBlobs[i] = cur
		cur += uint32(len(b))
	}
	rsrcSize := align4(cur)

	rsrc := make([]byte, rsrcSize)
	putU16 := func(off uint32, v uint16) { binary.LittleEndian.PutUint16(rsrc[off:], v) }
	putU32 := func(off uint32, v uint32) { binary.LittleEndian.PutUint32(rsrc[off:], v) }
	writeDir := func(off uint32, entries [][2]uint32) {
		putU16(off+14, uint16(len(entries))) // NumberOfIdEntries
		p := off + 16
		for _, e := range entries {
			putU32(p, e[0])
			putU32(p+4, e[1])
			p += 8
		}
	}

	// Root dir (IDs sorted ascending: 3 then 14).
	writeDir(offRoot, [][2]uint32{
		{rtIcon, dirBit | offTypeIcon},
		{rtGroupIcon, dirBit | offTypeGroup},
	})
	// RT_ICON dir: IDs 1..nIcons.
	iconDirEntries := make([][2]uint32, nIcons)
	for i := 0; i < nIcons; i++ {
		iconDirEntries[i] = [2]uint32{uint32(i + 1), dirBit | offLangIcons[i]}
	}
	writeDir(offTypeIcon, iconDirEntries)
	// RT_GROUP_ICON dir: ID 1.
	writeDir(offTypeGroup, [][2]uint32{{1, dirBit | offLangGroup}})

	// Language dirs.
	for i := 0; i < nIcons; i++ {
		writeDir(offLangIcons[i], [][2]uint32{{langENUS, offDataEntries[i]}})
	}
	writeDir(offLangGroup, [][2]uint32{{langENUS, offDataEntries[nIcons]}})

	// Data entries & blobs.
	for i, b := range blobs {
		eOff := offDataEntries[i]
		putU32(eOff, offBlobs[i])    // OffsetToData (relocated via IMAGE_REL_AMD64_ADDR32NB)
		putU32(eOff+4, uint32(len(b)))
		copy(rsrc[offBlobs[i]:], b)
	}

	// Assemble COFF object file.
	const (
		coffHeaderSize    = 20
		sectionHeaderSize = 40
		relocSize         = 10
		machineAMD64      = 0x8664
		relAMD64Addr32NB  = 0x0003
	)
	numRelocs := len(offDataEntries)
	ptrRawData := uint32(coffHeaderSize + sectionHeaderSize)
	ptrRelocs := ptrRawData + rsrcSize
	ptrSymbols := ptrRelocs + uint32(numRelocs*relocSize)

	var out bytes.Buffer
	// IMAGE_FILE_HEADER
	_ = binary.Write(&out, binary.LittleEndian, uint16(machineAMD64)) // Machine
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))            // NumberOfSections
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))            // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, ptrSymbols)           // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))            // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))            // SizeOfOptionalHeader
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))            // Characteristics

	// IMAGE_SECTION_HEADER (.rsrc)
	out.Write([]byte(".rsrc\x00\x00\x00"))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))          // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))          // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, rsrcSize)           // SizeOfRawData
	_ = binary.Write(&out, binary.LittleEndian, ptrRawData)         // PointerToRawData
	_ = binary.Write(&out, binary.LittleEndian, ptrRelocs)          // PointerToRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))          // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(numRelocs))  // NumberOfRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))          // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040)) // CNT_INITIALIZED_DATA | MEM_READ

	// Section raw data
	out.Write(rsrc)

	// Relocation entries (one per IMAGE_RESOURCE_DATA_ENTRY.OffsetToData)
	for _, eOff := range offDataEntries {
		_ = binary.Write(&out, binary.LittleEndian, eOff)
		_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // SymbolTableIndex (.rsrc)
		_ = binary.Write(&out, binary.LittleEndian, uint16(relAMD64Addr32NB))
	}

	// Symbol table: 1 symbol for .rsrc (18 bytes)
	out.Write([]byte(".rsrc\x00\x00\x00"))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&out, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // Type
	out.WriteByte(3)                                       // StorageClass = IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                                       // NumberOfAuxSymbols

	// String table (size = 4, empty)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))
	return out.Bytes()
}
