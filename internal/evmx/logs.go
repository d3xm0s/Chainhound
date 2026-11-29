package evmx

import (
	"math/big"
	"strings"
)

// zeroAddress - mint source and burn sink of token standards
const zeroAddress = "0x0000000000000000000000000000000000000000"

// maxBatchItems - upper bound of entries read from one ERC-1155 batch log
const maxBatchItems = 512

// event topics the decoder understands, derived from their signatures
var (
	topicTransfer       = topicOf("Transfer(address,address,uint256)")
	topicTransferSingle = topicOf("TransferSingle(address,address,address,uint256,uint256)")
	topicTransferBatch  = topicOf("TransferBatch(address,address,address,uint256[],uint256[])")
	topicDeposit        = topicOf("Deposit(address,uint256)")
	topicWithdrawal     = topicOf("Withdrawal(address,uint256)")
)

// rpcLog - one receipt log as nodes return it
type rpcLog struct {
	Address  string   `json:"address"`
	Topics   []string `json:"topics"`
	Data     string   `json:"data"`
	LogIndex string   `json:"logIndex"`
}

// rawMove - a value movement read from a log, before token metadata is known
type rawMove struct {
	kind    string   // KindToken or KindNFT
	token   string   // emitting contract, lowercase
	from    string   // lowercase
	to      string   // lowercase
	value   *big.Int // amount for fungible tokens, unit count for ERC-1155, nil for ERC-721
	tokenID *big.Int // set for NFT movements
	wrap    bool     // derived from a wrapped native Deposit or Withdrawal log
}

// decodeLogs - turn receipt logs into movements. Standard shapes only:
// ERC-20 Transfer (3 topics), ERC-721 Transfer (4 topics), ERC-1155 single and
// batch transfers, and Deposit or Withdrawal of contracts the caller vouches
// for as wrapped native assets. skipped counts Transfer-like logs with a
// non-standard layout, they are reported instead of being guessed at.
func decodeLogs(logs []rpcLog, wrapped func(contract string) bool) (moves []rawMove, skipped int) {
	for _, lg := range logs {
		if len(lg.Topics) == 0 {
			continue
		}
		token := lowerAddr(lg.Address)
		data, ok := hexBytes(lg.Data)
		if !ok {
			data = nil
		}
		switch strings.ToLower(lg.Topics[0]) {
		case topicTransfer:
			m, ok := decodeTransfer(token, lg.Topics, data)
			if !ok {
				skipped++
				continue
			}
			moves = append(moves, m)
		case topicTransferSingle:
			m, ok := decodeTransferSingle(token, lg.Topics, data)
			if !ok {
				skipped++
				continue
			}
			moves = append(moves, m)
		case topicTransferBatch:
			batch, ok := decodeTransferBatch(token, lg.Topics, data)
			if !ok {
				skipped++
				continue
			}
			moves = append(moves, batch...)
		case topicDeposit, topicWithdrawal:
			if wrapped == nil || !wrapped(token) || len(lg.Topics) != 2 || len(data) < 32 {
				continue
			}
			who, ok := topicAddress(lg.Topics[1])
			if !ok {
				continue
			}
			m := rawMove{kind: KindToken, token: token, value: new(big.Int).SetBytes(data[:32]), wrap: true}
			if strings.ToLower(lg.Topics[0]) == topicDeposit {
				m.from, m.to = token, who // wrap: the contract issues the wrapped asset
			} else {
				m.from, m.to = who, token // unwrap: the wrapped asset returns to the contract
			}
			moves = append(moves, m)
		}
	}
	return dropMirroredWraps(moves), skipped
}

// decodeTransfer - ERC-20 with the amount in data, ERC-721 with the id as fourth topic
func decodeTransfer(token string, topics []string, data []byte) (rawMove, bool) {
	if len(topics) != 3 && len(topics) != 4 {
		return rawMove{}, false
	}
	from, ok1 := topicAddress(topics[1])
	to, ok2 := topicAddress(topics[2])
	if !ok1 || !ok2 {
		return rawMove{}, false
	}
	if len(topics) == 4 {
		id, ok := hexBig(topics[3])
		if !ok {
			return rawMove{}, false
		}
		return rawMove{kind: KindNFT, token: token, from: from, to: to, tokenID: id}, true
	}
	if len(data) < 32 {
		return rawMove{}, false
	}
	return rawMove{kind: KindToken, token: token, from: from, to: to, value: new(big.Int).SetBytes(data[:32])}, true
}

// decodeTransferSingle - ERC-1155: operator, from, to as topics, id and value in data
func decodeTransferSingle(token string, topics []string, data []byte) (rawMove, bool) {
	if len(topics) != 4 || len(data) < 64 {
		return rawMove{}, false
	}
	from, ok1 := topicAddress(topics[2])
	to, ok2 := topicAddress(topics[3])
	if !ok1 || !ok2 {
		return rawMove{}, false
	}
	return rawMove{
		kind: KindNFT, token: token, from: from, to: to,
		tokenID: new(big.Int).SetBytes(data[:32]),
		value:   new(big.Int).SetBytes(data[32:64]),
	}, true
}

// decodeTransferBatch - ERC-1155 batch: two dynamic arrays of equal length in data
func decodeTransferBatch(token string, topics []string, data []byte) ([]rawMove, bool) {
	if len(topics) != 4 {
		return nil, false
	}
	from, ok1 := topicAddress(topics[2])
	to, ok2 := topicAddress(topics[3])
	if !ok1 || !ok2 {
		return nil, false
	}
	ids, ok := abiUintArray(data, 0)
	if !ok {
		return nil, false
	}
	values, ok := abiUintArray(data, 1)
	if !ok || len(ids) != len(values) {
		return nil, false
	}
	out := make([]rawMove, 0, len(ids))
	for i := range ids {
		out = append(out, rawMove{kind: KindNFT, token: token, from: from, to: to, tokenID: ids[i], value: values[i]})
	}
	return out, true
}

// abiUintArray - the dynamic uint256 array whose offset sits in head word slot
func abiUintArray(data []byte, slot int) ([]*big.Int, bool) {
	off, ok := wordInt(word(data, slot))
	if !ok || off%32 != 0 || off > len(data)-32 {
		return nil, false
	}
	n, ok := wordInt(data[off : off+32])
	if !ok || n > maxBatchItems || n > (len(data)-off-32)/32 {
		return nil, false
	}
	out := make([]*big.Int, n)
	for i := 0; i < n; i++ {
		start := off + 32 + i*32
		out[i] = new(big.Int).SetBytes(data[start : start+32])
	}
	return out, true
}

// dropMirroredWraps - some wrapped assets emit a mint or burn Transfer next to
// Deposit or Withdrawal; the Transfer already tells the story, the wrap
// movement would count the same value twice
func dropMirroredWraps(moves []rawMove) []rawMove {
	type movement struct{ token, from, to, amount string }
	mirrors := make(map[movement]bool)
	for _, m := range moves {
		if m.wrap || m.kind != KindToken || m.value == nil {
			continue
		}
		if m.from == zeroAddress {
			mirrors[movement{m.token, m.token, m.to, m.value.Text(16)}] = true
		}
		if m.to == zeroAddress {
			mirrors[movement{m.token, m.from, m.token, m.value.Text(16)}] = true
		}
	}
	if len(mirrors) == 0 {
		return moves
	}
	out := moves[:0]
	for _, m := range moves {
		if m.wrap && m.value != nil && mirrors[movement{m.token, m.from, m.to, m.value.Text(16)}] {
			continue
		}
		out = append(out, m)
	}
	clear(moves[len(out):])
	return out
}
