package delta

import "bytes"

const (
	xdeltaBlockSize     = 64
	xdeltaMaxCandidates = 64
	xdeltaGoodMatch     = 1024
)

func buildSourceIndex(source []byte) map[uint32][]int {
	index := make(map[uint32][]int)
	if len(source) < xdeltaBlockSize {
		return index
	}
	hash := rollingHash(source[:xdeltaBlockSize])
	index[hash] = append(index[hash], 0)
	for position := 1; position+xdeltaBlockSize <= len(source); position++ {
		hash = rollHash(hash, source[position-1], source[position+xdeltaBlockSize-1])
		index[hash] = append(index[hash], position)
	}
	return index
}

func buildWindow(source, target []byte, sourceOffset int64) Window {
	window := Window{SourceOffset: sourceOffset, SourceLength: len(source), TargetLength: len(target)}
	// libsvn_delta/text_delta.c:156 and xdelta.c:383-395. Imports and
	// unchanged windows need neither a match table nor a rolling scan.
	if len(source) == 0 {
		appendLiteral(&window, target)
		return window
	}
	if len(target) > 0 && bytes.HasPrefix(source, target) {
		window.Ops = []Op{{Kind: OpSource, Length: len(target)}}
		return window
	}
	// xdelta.c:383-401: a prefix or trailer saves space above four bytes.
	position := 0
	for position < min(len(source), len(target)) && source[position] == target[position] {
		position++
	}
	if position > 4 {
		window.Ops = append(window.Ops, Op{Kind: OpSource, Length: position})
	} else {
		position = 0
	}
	literalStart := position
	var index map[uint32][]int
	if len(source) >= xdeltaBlockSize && len(target)-position >= xdeltaBlockSize {
		index = buildSourceIndex(source)
	}
	for index != nil && position+xdeltaBlockSize <= len(target) {
		matchOffset, matchLength := -1, 0
		hash := rollingHash(target[position : position+xdeltaBlockSize])
		candidates := index[hash]
		if len(candidates) > xdeltaMaxCandidates {
			candidates = candidates[:xdeltaMaxCandidates]
		}
		for _, candidate := range candidates {
			if !bytes.Equal(source[candidate:candidate+xdeltaBlockSize], target[position:position+xdeltaBlockSize]) {
				continue
			}
			length := xdeltaBlockSize
			for candidate+length < len(source) && position+length < len(target) && source[candidate+length] == target[position+length] {
				length++
			}
			if length > matchLength {
				matchOffset, matchLength = candidate, length
				if matchLength >= xdeltaGoodMatch {
					break
				}
			}
		}
		if matchLength == 0 {
			position++
			continue
		}
		appendLiteral(&window, target[literalStart:position])
		window.Ops = append(window.Ops, Op{Kind: OpSource, Offset: matchOffset, Length: matchLength})
		position += matchLength
		literalStart = position
	}
	// store_delta_trailer only examines the pending insert.
	end := 0
	for end < min(len(source), len(target)-literalStart) && source[len(source)-1-end] == target[len(target)-1-end] {
		end++
	}
	if end <= 4 {
		end = 0
	}
	appendLiteral(&window, target[literalStart:len(target)-end])
	if end != 0 {
		window.Ops = append(window.Ops, Op{Kind: OpSource, Offset: len(source) - end, Length: end})
	}
	return window
}

func appendLiteral(window *Window, literal []byte) {
	if len(literal) == 0 {
		return
	}
	offset := len(window.NewData)
	window.NewData = append(window.NewData, literal...)
	window.Ops = append(window.Ops, Op{Kind: OpNew, Offset: offset, Length: len(literal)})
}

func rollingHash(block []byte) uint32 {
	var low, high uint32
	for index, value := range block {
		low += uint32(value)
		high += uint32(len(block)-index) * uint32(value)
	}
	return low | high<<16
}

func rollHash(hash uint32, outgoing, incoming byte) uint32 {
	low := uint32(uint16(hash)) - uint32(outgoing) + uint32(incoming)
	high := uint32(uint16(hash>>16)) - uint32(xdeltaBlockSize)*uint32(outgoing) + low
	return uint32(uint16(low)) | uint32(uint16(high))<<16
}
