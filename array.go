package php

import (
	"fmt"
	"math"
	"math/bits"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"sync/atomic"
)

// Pair is an entry in insertion order. Array normalizes keys using PHP rules.
type Pair struct{ Key, Value Value }

type key struct {
	s    string
	i    int64
	text bool
}

func stringKey(s string) key { return key{s: s, i: shortText(s), text: true} }
func (k key) textMatches(v *Value) bool {
	return v.kind == KindString && v.n == k.i && (k.i != 0 || v.str() == k.s)
}

func (k key) value() Value {
	if k.text {
		return Value{kind: KindString, n: k.i, data: k.s}
	}
	return Int(k.i)
}
func keyOf(v Value) (key, bool) {
	switch v.kind {
	case KindInt, KindBool, KindFloat:
		return key{i: v.Int()}, true
	case KindNull:
		return stringKey(""), true
	case KindString:
		s := v.str()
		if len(s) > 0 && len(s) <= 20 && (s == "0" || s[0] >= '1' && s[0] <= '9' || s[0] == '-' && len(s) > 1 && s[1] != '0') {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return key{i: i}, true
			}
		}
		return key{s: s, i: v.n, text: true}, true
	}
	return key{}, false
}
func mustKey(v Value) key {
	k, ok := keyOf(v)
	if !ok {
		fail("TypeError", "illegal array key of type %s", v.kind)
	}
	return k
}
func (v Value) share() Value {
	if v.kind == KindArray {
		// A shared host input may have hundreds of concurrent readers. Do
		// not issue a cache-invalidating write once the bit is permanently set.
		if a := v.arr(); !a.shared.Load() {
			a.shared.Store(true)
		}
	}
	return v
}
func (v Value) read() Value {
	if v.kind == kindRef {
		v = *v.target()
	}
	if v.kind == kindUndefined {
		return Null()
	}
	return v
}
func (v *Value) target() *Value {
	if v.kind == kindRef {
		return v.refTarget()
	}
	return v
}

// When the kind is known, the target never aliases a temporary copy
// of the Value itself. Keep those copies off the heap during scans.
func (v Value) refTarget() *Value {
	if v.n != 0 {
		return &v.data.(*bindingCell).value
	}
	return v.data.(*Value)
}
func reference(v *Value) Value {
	if v.kind != kindRef {
		p := new(Value)
		*p = v.read()
		*v = Value{kind: kindRef, data: p}
	}
	return v.promote()
}

// The tagged reference form tracks a cell until explicit promotion.
// A VM reusing global cells retains only ones that never escaped.
// An element bound to a variable tracks that variable until rebinding,
// unset or frame exit. Copying the reference to another member or capturing
// it makes the owner count insufficient. A suspended generator may disappear
// without releasing its bindings, so a positive count then needs a scan.
type bindingCell struct {
	value       Value
	bindings    int
	escaped     bool
	suspendable bool
}

func borrow(v *Value) Value {
	if v.kind != kindRef {
		*v = Value{kind: kindRef, n: 1, data: &bindingCell{value: v.read()}}
	}
	if v.n != 0 {
		v.data.(*bindingCell).bindings++
	}
	return *v
}
func (v Value) dropBinding() {
	if v.kind == kindRef && v.n != 0 {
		v.data.(*bindingCell).bindings--
	}
}
func (v Value) promote() Value {
	if v.kind == kindRef && v.n != 0 {
		c := v.data.(*bindingCell)
		c.escaped = true
		return Value{kind: kindRef, data: &c.value}
	}
	return v
}

// Packed arrays use their slice offsets directly. Tiny non-packed arrays
// (often records) can be searched in place. Promote larger ones to a hash
// index. A bounded sparse set of small integer keys uses byte offsets
// instead of hashing. Copies separate only on writes.
const smallMapLimit = 8

// Offset plus one, keeping zero available for "not present". Iteration
// always follows items, including for reordered and deleted integer keys.
type intIndex [128]uint8

// Lists with holes commonly outgrow the byte index after a filter.
// Keep the second tier bounded and use it only for at least 64 entries.
type wideIndex [1024]uint16

// Most arrays are packed or tiny. Keep optional large-key indexes and
// deletion history out of their headers. They have different lifetimes:
// rebuilding the key index must preserve a live reference cursor.
type arrayExtras struct {
	index       map[key]int
	dense       *intIndex
	wide        *wideIndex
	order       *iterationOrder
	packedWidth uint64 // retained PHP capacity after a smaller explicit tail
	traversal   *byte  // shared by write-time separations of a reference iteration
}
type array struct {
	id     *owner
	items  []Pair
	extra  *arrayExtras
	next   int64
	shape  atomic.Uint64
	shared atomic.Bool
	hasInt bool
	small  bool
	byRef  bool
	origin arrayOrigin
}

// Host and scratch eligibility never survive a clone. The distinction
// between PHP's packed and mixed storage can survive a return to list
// keys, and changes when array_values and array_merge copy references.
type arrayOrigin uint8

const (
	ordinaryArray arrayOrigin = iota
	hostArray                 // Go constructors already shared every child
	packedScratch             // private sort result or indexed copy at the top level
	mixedArray                // key-preserving sort or removed mixed keys
	iteratorArgs              // unpacked Traversable yields have no writable offsets
	emptyPacked               // initialized packed table after removing its last item
)

// A reference traversal has a live cursor, even across nested loops or
// suspended generators. Once a deletion compacts the slice, store stable
// insertion numbers. The array never retains an iterator or a frame.
type iterationOrder struct {
	ids  []int64
	next int64
}

func (a *array) extras() *arrayExtras {
	if a.extra == nil {
		a.extra = new(arrayExtras)
	}
	return a.extra
}
func (a *array) history() *iterationOrder {
	if a.extra == nil {
		return nil
	}
	return a.extra.order
}

// A reference iterator follows its source cell, even if the variable is
// later unset or rebound. A plain assignment starts a different array at
// offset zero. Copy on write preserves the traversal and insertion numbers.
// Use an independent identity so no array retains its predecessor or frame.
type referenceIteration struct {
	cell      *Value
	traversal *byte
}

func (a *array) startTraversal(r *run) *byte {
	if a.extra == nil || a.extra.traversal == nil {
		r.alloc(64)
		a.extras().traversal = new(byte)
	}
	a.id, a.byRef = r.vm.id, true
	return a.extra.traversal
}

func (it *referenceIteration) current(r *run, cursor *int64) *array {
	if it.cell.kind != KindArray {
		return nil
	}
	a := it.cell.arr()
	if a.extra == nil || a.extra.traversal != it.traversal {
		a = r.writable(it.cell)
		it.traversal = a.startTraversal(r)
		*cursor = 0
	}
	return a
}

func (a *array) continueTraversal(r *run, b *array) {
	if a.extra == nil || a.extra.traversal == nil {
		return
	}
	r.alloc(48)
	b.id, b.byRef = r.vm.id, true
	b.extras().traversal = a.extra.traversal
	if o := a.history(); o != nil {
		r.allocItems(len(o.ids), 8, 32)
		b.extra.order = &iterationOrder{ids: slices.Clone(o.ids), next: o.next}
	}
}

func (a *array) startOrder(r *run) {
	n := len(a.items)
	r.alloc(32 + 8*n)
	seq := &iterationOrder{ids: make([]int64, n), next: int64(n)}
	for i := range seq.ids {
		seq.ids[i] = int64(i)
	}
	a.extras().order = seq
}

func (a *array) addOrdinal() {
	if o := a.history(); o != nil {
		o.ids = append(o.ids, o.next)
		o.next++
	}
}

func (a *array) refOffset(cursor *int64) int {
	o := a.history()
	if o == nil {
		i := int(*cursor)
		*cursor += 1
		return i
	}
	i, _ := slices.BinarySearch(o.ids, *cursor)
	if i < len(a.items) {
		*cursor = o.ids[i] + 1
	}
	return i
}

// Indexed PHP writes conservatively set the owner even for ordinary
// values. A completed shape check proves a published snapshot has no
// mutable reference cells. Only use this shortcut for read-only plans.
func (a *array) mayHaveRefs() bool { return a.id != nil && a.shape.Load() == 0 }

func (a *array) packed() bool { return !a.small && !a.indexed() }

// packed reports the current key sequence, as required by array_is_list.
// A PHP hash table can still have exactly that sequence.
func (a *array) packedStorage() bool { return a.packed() && a.origin != mixedArray }

// A packed table may have holes. After the last removal it still
// differs from a fresh empty array, even with the same append cursor.
func (a *array) initializedPacked() bool {
	return a.origin != mixedArray && (len(a.items) > 0 || a.origin == emptyPacked)
}

// Only these empty tables can retain a storage layout on an in-place
// PHP write. A plain container can still hold one of them by value.
func (a *array) hasEmptyHistory() bool {
	return len(a.items) == 0 && (a.origin == mixedArray || a.origin == emptyPacked)
}

func (a *array) indexed() bool {
	return a.extra != nil && (a.extra.index != nil || a.extra.dense != nil || a.extra.wide != nil)
}

const inlinePairs = 8

func makeArray(capacity int) Value {
	// A short literal, tuple or record usually keeps its original size.
	// Store the backing array in the same allocation as the header.
	var a *array
	switch capacity {
	case 1:
		t := new(struct {
			array
			buf [1]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case 2:
		t := new(struct {
			array
			buf [2]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case 3:
		t := new(struct {
			array
			buf [3]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case 4:
		t := new(struct {
			array
			buf [4]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case 5:
		t := new(struct {
			array
			buf [5]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case 6:
		t := new(struct {
			array
			buf [6]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case 7:
		t := new(struct {
			array
			buf [7]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	case inlinePairs:
		t := new(struct {
			array
			buf [inlinePairs]Pair
		})
		a = &t.array
		a.items = t.buf[:0]
	default:
		return Value{kind: KindArray, data: &array{items: make([]Pair, 0, capacity)}}
	}
	return Value{kind: KindArray, data: a}
}

// An inline backing store remains reachable with the header after growth.
// Clear its previous pointers so removed rows and cycles can be collected.
func (a *array) reserve(n int) {
	if cap(a.items)-len(a.items) >= n {
		return
	}
	old := a.items
	a.items = slices.Grow(old, n)
	if cap(old) <= inlinePairs {
		clear(old)
	}
}

// The first append gives us a length hint, not a promise: later code
// may filter, break or throw. Bound speculative capacity for longer
// projections across the entire run. Every entry is still charged at the
// original append, including after a partial or interrupted projection.
const maxListHints = 256

func (a *array) reserveList(r *run, it *Value) {
	if it.kind != kindIterator || it.n != 1 || a.next != 0 || !a.packed() {
		return
	}
	rows, ok := it.data.(*array)
	if !ok {
		return
	}
	n := len(rows.items)
	if n <= 2 || n > maxListHints || n > r.vm.limits.MaxArray || int64((n-1)*128) > r.memory {
		return
	}
	if n > inlinePairs {
		total := int(r.listHints) + n
		if total > maxListHints || int64(total*128) > r.memory/8 {
			return
		}
		r.listHints = uint16(total)
	}
	a.items = make([]Pair, 0, n)
}

// Store fields directly in their final slot. A whole Pair temporary is
// large, and copying it on every append dominates short integer loops.
func (p *Pair) setInts(k, v int64) {
	p.Key = Int(k)
	p.Value = Int(v)
}

func (a *array) appendPair(k, v Value) {
	n := len(a.items)
	if n == cap(a.items) {
		// Only grow [] after the first append. Skip the one-item
		// growth for lists without inflating empty or associative arrays.
		if n == 0 && k.kind == KindInt && k.n == 0 {
			a.items = make([]Pair, 0, 2)
		} else {
			a.reserve(1)
		}
	}
	a.items = a.items[:n+1]
	a.items[n].Key = k
	a.items[n].Value = v
}

// A fresh [] assignment may reuse a small private packed buffer. A
// snapshot, foreach alias, or host export permanently disables this path.
func (a *array) resetPacked() bool {
	if a.shared.Load() || a.id != nil || !a.packed() || cap(a.items) > 4096 {
		return false
	}
	a.truncatePacked(len(a.items) >= 32 && plainIntegers(a))
	return true
}
func (a *array) truncatePacked(integers bool) {
	// Integer-only packed pairs have no pointers to retain. All users
	// of spare capacity overwrite each complete pair before publishing.
	if !integers {
		clear(a.items)
	}
	a.items = a.items[:0]
	a.origin = ordinaryArray
	a.extra = nil
	a.next = 0
	a.hasInt = false
}
func (a *array) find(k key) (int, bool) {
	if a.extra != nil && a.extra.dense != nil {
		if !k.text && uint64(k.i) < uint64(len(a.extra.dense)) {
			i := a.extra.dense[k.i]
			return int(i) - 1, i != 0
		}
		return 0, false
	}
	if a.extra != nil && a.extra.wide != nil {
		if !k.text && uint64(k.i) < uint64(len(a.extra.wide)) {
			i := a.extra.wide[k.i]
			return int(i) - 1, i != 0
		}
		return 0, false
	}
	if a.extra != nil && a.extra.index != nil {
		i, ok := a.extra.index[k]
		return i, ok
	}
	if a.small {
		if k.text {
			for i := range a.items {
				p := &a.items[i].Key
				if k.textMatches(p) {
					return i, true
				}
			}
		} else {
			for i := range a.items {
				p := &a.items[i].Key
				if p.kind == KindInt && p.n == k.i {
					return i, true
				}
			}
		}
		return 0, false
	}
	if !k.text && k.i >= 0 && k.i < int64(len(a.items)) {
		return int(k.i), true
	}
	return 0, false
}
func indexOffsets[T uint8 | uint16](rows []Pair, positions []T) bool {
	if len(rows) > len(positions) {
		return false
	}
	for n := range rows {
		k := &rows[n].Key
		if k.kind != KindInt || uint64(k.n) >= uint64(len(positions)) {
			return false
		}
		positions[k.n] = T(n + 1)
	}
	return true
}

func (a *array) indexWide() bool {
	if len(a.items) < 64 || len(a.items) > len(wideIndex{}) || a.items[0].Key.kind != KindInt {
		return false
	}
	var positions wideIndex
	if !indexOffsets(a.items, positions[:]) {
		return false
	}
	e := a.extras()
	if e.wide == nil {
		e.wide = new(wideIndex)
	}
	*e.wide = positions
	e.dense, e.index = nil, nil
	return true
}

func (a *array) indexInts() bool {
	var positions intIndex
	if !indexOffsets(a.items, positions[:]) {
		return a.indexWide()
	}
	if a.extra == nil {
		x := new(struct {
			arrayExtras
			buf intIndex
		})
		x.dense = &x.buf
		a.extra = &x.arrayExtras
	} else if a.extra.dense == nil {
		a.extra.dense = new(intIndex)
	}
	*a.extra.dense = positions
	a.extra.wide = nil
	return true
}

func (a *array) reindex() {
	a.small = false
	for i := range a.items {
		k := &a.items[i].Key
		if k.kind == KindInt && k.n == int64(i) {
			continue
		}
		if len(a.items) <= smallMapLimit {
			a.small = true
			break
		}
		if a.indexInts() {
			a.extra.index = nil
			return
		}
		idx := make(map[key]int, len(a.items))
		for j := range a.items {
			idx[mustKey(a.items[j].Key)] = j
		}
		extra := a.extras()
		extra.index, extra.dense, extra.wide = idx, nil, nil
		return
	}
	if a.extra != nil {
		if a.extra.order == nil && a.extra.packedWidth == 0 && a.extra.traversal == nil {
			a.extra = nil
		} else {
			a.extra.index, a.extra.dense, a.extra.wide = nil, nil, nil
		}
	}
}

// The caller has proved there are no references. Nested arrays
// must still separate on the first write through either parent.
func copyPlainRows(dst, src []Pair, origin arrayOrigin) {
	copy(dst, src)
	if origin != hostArray {
		for i := range dst {
			if v := &dst[i].Value; v.kind == KindArray {
				v.share()
			}
		}
	}
}

// A sort immediately invalidates the offset index. Copy the entries and
// preserve child snapshots, but build the index only after the final order.
func (a *array) copyItems(c *arrayCopy) *array {
	b := makeArray(len(a.items)).arr()
	b.items = b.items[:len(a.items)]
	b.id, b.small = a.id, a.small
	b.keepKeyHistory(a)
	copy(b.items, a.items)
	if a.origin != hostArray {
		for i := range b.items {
			v := &b.items[i].Value
			if v.kind != kindRef {
				if v.kind == KindArray {
					v.share()
				}
				continue
			}
			// A self-reference must keep pointing to the old table.
			if p := v.refTarget(); p.kind == KindArray && p.arr() == a {
				b.items[i].Value = v.promote()
			} else {
				b.items[i].Value = c.reference(*v)
			}
		}
	}
	return b
}

func (a *array) keepKeyHistory(src *array) {
	a.next, a.hasInt = src.next, src.hasInt
	// A duplicated empty PHP table retains the next free integer but
	// starts with fresh storage, even when the source had mixed keys.
	if len(src.items) == 0 {
		return
	}
	a.inheritStorage(src)
}

func (a *array) inheritStorage(src *array) {
	if src.origin == mixedArray {
		a.origin = mixedArray
	} else {
		if len(a.items) == 0 && src.initializedPacked() {
			a.origin = emptyPacked
		}
		if src.extra != nil && src.extra.packedWidth != 0 {
			a.extras().packedWidth = src.extra.packedWidth
		}
	}
}

func (a *array) clone(r *run) *array {
	return a.duplicate(&arrayCopy{r: r, src: a})
}

func (a *array) duplicate(c *arrayCopy) *array {
	b := a.copyItems(c)
	if a.indexed() {
		b.reindex()
	}
	return b
}
func (a *array) put(k key, v Value) {
	if i, ok := a.find(k); ok {
		a.items[i].Value = v
		return
	}
	a.insert(k, k.value(), v)
}

// Keep an immutable string key's existing payload. PHP converts numeric
// string keys, booleans and null before insertion.
func (a *array) putKey(k key, source, v Value) {
	if i, ok := a.find(k); ok {
		a.items[i].Value = v
		return
	}
	a.insertKey(k, source, v)
}

func (a *array) insertKey(k key, source, v Value) {
	if !k.text || source.kind != KindString {
		source = k.value()
	}
	a.insert(k, source, v)
}

// Account for a newly inserted integer key, including when the first is
// negative or MaxInt64 itself has been used.
func (a *array) trackInt(pos int, i int64) {
	if a.origin != mixedArray && (i != int64(pos) || i < a.next || !a.packed()) {
		a.trackSparseKey(pos, i)
	}
	if i >= a.next || !a.hasInt {
		a.hasInt = true
		a.next = i
		if i < math.MaxInt64 {
			a.next++
		}
	}
}

// A packed PHP table starts at eight slots. A sparse insert can grow
// it by one power of two when over half full. Inserting into the middle
// of existing offsets, or leaving a wider gap, needs mixed storage.
func (a *array) trackSparseKey(pos int, i int64) {
	if i < 0 || pos > 0 && (a.items[pos-1].Key.kind != KindInt || i < a.items[pos-1].Key.n) {
		a.origin = mixedArray
		return
	}
	width := uint64(8)
	if pos != 0 && a.next > 8 {
		width = uint64(1) << bits.Len64(uint64(a.next-1))
	}
	if a.extra != nil {
		width = max(width, a.extra.packedWidth)
	}
	if uint64(i) >= width && (uint64(i)-width >= width || uint64(pos) <= width/2) {
		a.origin = mixedArray
		return
	}
	// Unset alone keeps the append cursor. Explicitly restoring an
	// earlier tail in packed storage sets it to the new offset plus one.
	if i < a.next {
		if width > 8 && uint64(i) < width/2 {
			a.extras().packedWidth = width
		}
		a.next = i
	}
}

// insert appends a missing key. normalized must equal k.value(). Passing
// an existing string Value avoids a second interface box on indexed writes.
func (a *array) insert(k key, normalized, v Value) {
	n := len(a.items)
	if !k.text {
		a.trackInt(n, k.i)
	} else {
		a.origin = mixedArray
	}
	a.addOrdinal()
	a.appendPair(normalized, v)
	if a.extra != nil && a.extra.dense != nil {
		if k.text || uint64(k.i) >= uint64(len(a.extra.dense)) {
			a.reindex()
		} else {
			a.extra.dense[k.i] = uint8(n + 1)
		}
	} else if a.extra != nil && a.extra.wide != nil {
		if k.text || uint64(k.i) >= uint64(len(a.extra.wide)) {
			a.reindex()
		} else {
			a.extra.wide[k.i] = uint16(n + 1)
		}
	} else if a.extra != nil && a.extra.index != nil {
		a.extra.index[k] = n
	} else if a.small || k.text || k.i != int64(n) {
		if n < smallMapLimit {
			a.small = true
		} else {
			a.reindex()
		}
	}
}
func (a *array) append(v Value) {
	// Consecutive keys need neither a hash lookup nor reindexing.
	if a.packed() && a.next == int64(len(a.items)) {
		a.addOrdinal()
		a.appendPair(Int(a.next), v)
		a.hasInt = true
		a.next++
		return
	}
	if a.next == math.MaxInt64 {
		if _, ok := a.find(key{i: a.next}); ok {
			fail("Error", "cannot append after PHP_INT_MAX")
		}
	}
	a.put(key{i: a.next}, v)
}
func (a *array) remove(k key) {
	if i, ok := a.find(k); ok {
		// Removing a string key can restore list order without
		// restoring packed PHP storage.
		if k.text {
			a.origin = mixedArray
		}
		if o := a.history(); o != nil {
			o.ids = slices.Delete(o.ids, i, i+1)
		}
		copy(a.items[i:], a.items[i+1:])
		a.items[len(a.items)-1] = Pair{}
		a.items = a.items[:len(a.items)-1]
		if len(a.items) == 0 && a.origin != mixedArray {
			a.origin = emptyPacked
			if a.next > 8 {
				// In-place deletion can reuse the existing packed capacity.
				e := a.extras()
				e.packedWidth = max(e.packedWidth, uint64(1)<<bits.Len64(uint64(a.next-1)))
			}
		}
		if i != len(a.items) || !a.packed() {
			a.reindex()
		}
	}
}
func (a *array) lookup(k key) (Value, bool) {
	i, ok := a.find(k)
	if !ok {
		return Null(), false
	}
	return a.items[i].Value.read(), true
}

// dataShape is a proof that a published array contains only plain scalar
// data and other such arrays. Zero means unknown. Pack the largest child
// width, a flag for empty tables with storage history, and one plus the
// nesting depth in a single atomic publication. Never cache identities.
type dataShape uint64

const (
	depthMask       dataShape = 1<<9 - 1
	emptyHistoryBit dataShape = 1 << 9
	widthShift                = 10
)

func (s dataShape) fits(depth, limit int) bool {
	return s != 0 && depth+int(s&depthMask) <= 257 && s>>widthShift <= dataShape(limit)
}

func (s dataShape) nested(child dataShape, width int) dataShape {
	if s == 0 || child == 0 || child&depthMask > 256 || uint64(width) > math.MaxUint64>>widthShift {
		return 0
	}
	widest := max(s>>widthShift, child>>widthShift, dataShape(width))
	depth := max(s&depthMask, (child&depthMask)+1)
	return widest<<widthShift | (s|child)&emptyHistoryBit | depth
}

func (s dataShape) add(v Value) dataShape {
	if v.kind < KindArray {
		return s
	}
	if v.kind != KindArray {
		return 0
	}
	a := v.arr()
	return s.nested(dataShape(a.shape.Load()), len(a.items))
}

func (v Value) publish(shape dataShape) Value {
	a := v.arr()
	a.origin = hostArray
	a.shape.Store(uint64(shape))
	return v.share()
}

// Allocate final positions for a packed result of known size. The caller
// fills every pair directly before publishing the array.
func makeList(n int) Value {
	v := makeArray(n)
	a := v.arr()
	a.items = a.items[:n]
	a.next = int64(n)
	a.hasInt = n > 0
	return v
}

// List builds a packed PHP array.
func List(values ...Value) Value {
	v := makeList(len(values))
	shape := dataShape(1)
	for i, x := range values {
		shape = shape.add(x)
		v.arr().items[i] = Pair{Int(int64(i)), x.share()}
	}
	return v.publish(shape)
}

// Array builds a PHP array. Later values with equal keys replace earlier
// values in place. Use List to generate sequential integer keys.
func Array(entries ...Pair) (Value, error) {
	return (&conversion{}).pairs(entries)
}
func (b *conversion) pairs(entries []Pair) (Value, error) {
	v := makeArray(len(entries))
	shape := dataShape(1)
	for i, p := range entries {
		b.poll(i)
		shape = shape.add(p.Value)
		k, ok := keyOf(p.Key)
		if !ok {
			return Null(), fmt.Errorf("invalid PHP key %s", p.Key.kind)
		}
		v.arr().putKey(k, p.Key, p.Value.share())
	}
	return v.publish(shape), nil
}

// Lookup returns an array member, distinguishing a missing key from null.
func (v Value) Lookup(k Value) (Value, bool) {
	if v.kind != KindArray {
		return Null(), false
	}
	normalized, ok := keyOf(k)
	if !ok {
		return Null(), false
	}
	val, ok := v.arr().lookup(normalized)
	return val.share(), ok
}

// PairAt reads one element by its zero-based iteration position, not by
// its PHP key. Non-arrays and out-of-range positions return false. Like
// Pairs it dereferences the value and shares nested arrays on write.
// Each call observes one position. Use Pairs for a single snapshot.
func (v Value) PairAt(position int) (Pair, bool) {
	if v.kind != KindArray || uint(position) >= uint(len(v.arr().items)) {
		return Pair{}, false
	}
	p := &v.arr().items[position]
	return Pair{p.Key, p.Value.read().share()}, true
}

// Pairs returns a shallow snapshot. Mutating the returned slice does not
// change the array. Object handles still refer to their original objects.
func (v Value) Pairs() []Pair {
	if v.kind != KindArray {
		return nil
	}
	pairs := make([]Pair, len(v.arr().items))
	for i, p := range v.arr().items {
		pairs[i] = Pair{p.Key, p.Value.read().share()}
	}
	return pairs
}

// Common host containers avoid reflection, but keep the same depth,
// PHP key normalization, deterministic map ordering and sharing rules.
func fromIntegers[T int | int64](b *conversion, values []T, depth int) (Value, error) {
	if depth >= 64 && len(values) > 0 {
		return Null(), fmt.Errorf("Go value nesting exceeds 64")
	}
	if e := b.reserve(len(values)); e != nil {
		return Null(), e
	}
	v := makeList(len(values))
	// makeList returns a zeroed backing array. Fill only the scalar fields:
	// both interface words are already nil. Reused arrays need setInts.
	items := v.arr().items
	for i, x := range values {
		b.poll(i)
		p := &items[i]
		p.Key.kind, p.Key.n = KindInt, int64(i)
		p.Value.kind, p.Value.n = KindInt, int64(x)
	}
	return v.publish(1), nil
}

func fromSlice[T any](b *conversion, values []T, depth int) (Value, error) {
	if e := b.reserve(len(values)); e != nil {
		return Null(), e
	}
	a := makeList(len(values))
	shape := dataShape(1)
	for i := range values {
		b.poll(i)
		v, e := b.value(values[i], depth+1)
		if e != nil {
			return Null(), e
		}
		shape = shape.add(v)
		a.arr().items[i] = Pair{Int(int64(i)), v}
	}
	return a.publish(shape), nil
}

// Map keys are unique strings. Only canonical decimal spellings convert
// to integer keys, so two distinct strings cannot collide after conversion.
func (a *array) insertString(k string, v Value) {
	key, _ := keyOf(String(k))
	a.insert(key, key.value(), v)
}

func fromStringMap[T any](b *conversion, values map[string]T, depth int) (Value, error) {
	if e := b.reserve(len(values)); e != nil {
		return Null(), e
	}
	var small [smallMapLimit]string
	keys := small[:0]
	if len(values) > cap(keys) {
		keys = make([]string, 0, len(values))
	}
	for k := range values {
		b.poll(len(keys))
		keys = append(keys, k)
	}
	slices.Sort(keys)
	a := makeArray(len(keys))
	shape := dataShape(1)
	for i, k := range keys {
		b.poll(i)
		v, e := b.value(values[k], depth+1)
		if e != nil {
			return Null(), e
		}
		shape = shape.add(v)
		a.arr().insertString(k, v)
	}
	return a.publish(shape), nil
}

func (b *conversion) container(x any, depth int) (Value, error) {
	r := reflect.ValueOf(x)
	switch r.Kind() {
	case reflect.Map:
		if r.Type().Key().Kind() != reflect.String {
			return Null(), fmt.Errorf("Go map needs string keys")
		}
		if e := b.reserve(r.Len()); e != nil {
			return Null(), e
		}
		keys := r.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		a := makeArray(len(keys))
		shape := dataShape(1)
		for i, k := range keys {
			b.poll(i)
			v, e := b.value(r.MapIndex(k).Interface(), depth+1)
			if e != nil {
				return Null(), e
			}
			shape = shape.add(v)
			a.arr().insertString(k.String(), v)
		}
		return a.publish(shape), nil
	case reflect.Array, reflect.Slice:
		if e := b.reserve(r.Len()); e != nil {
			return Null(), e
		}
		a := makeList(r.Len())
		shape := dataShape(1)
		for i := 0; i < r.Len(); i++ {
			b.poll(i)
			v, e := b.value(r.Index(i).Interface(), depth+1)
			if e != nil {
				return Null(), e
			}
			shape = shape.add(v)
			a.arr().items[i] = Pair{Int(int64(i)), v}
		}
		return a.publish(shape), nil
	}
	return Null(), fmt.Errorf("unsupported Go type %T", x)
}

// A slice of small records often repeats the same field names. Check
// all keys before converting any child: a changed schema must still
// report errors in sorted order. Reuse only the immutable string keys.
func fromRecords(b *conversion, rows []map[string]any, depth int) (Value, error) {
	if depth >= 64 && len(rows) != 0 {
		return Null(), fmt.Errorf("Go value nesting exceeds 64")
	}
	if e := b.reserve(len(rows)); e != nil {
		return Null(), e
	}
	result := makeList(len(rows))
	var previous *array
	shape := dataShape(1)
	for i, row := range rows {
		b.poll(i)
		v, err := fromRecord(b, row, previous, depth+1)
		if err != nil {
			return Null(), err
		}
		previous = v.arr()
		shape = shape.add(v)
		result.arr().items[i] = Pair{Int(int64(i)), v}
	}
	return result.publish(shape), nil
}

func fromRecord(b *conversion, row map[string]any, prev *array, depth int) (Value, error) {
	if prev == nil || prev.hasInt || len(row) != len(prev.items) || len(row) > smallMapLimit {
		return fromStringMap(b, row, depth)
	}
	var fields [smallMapLimit]any
	for i := range prev.items {
		v, ok := row[prev.items[i].Key.str()]
		if !ok {
			return fromStringMap(b, row, depth)
		}
		fields[i] = v
	}
	if e := b.reserve(len(row)); e != nil {
		return Null(), e
	}
	result := makeArray(len(row))
	a := result.arr()
	a.small = len(row) > 0
	a.items = a.items[:len(row)]
	shape := dataShape(1)
	for i, x := range fields[:len(row)] {
		v, err := b.value(x, depth+1)
		if err != nil {
			return Null(), err
		}
		shape = shape.add(v)
		a.items[i] = Pair{prev.items[i].Key, v}
	}
	return result.publish(shape), nil
}
