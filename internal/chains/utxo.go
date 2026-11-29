package chains

import (
	"fmt"
	"strconv"
)

const utxoUnitsPerCoin = 100_000_000

type utxoOutput struct {
	address string
	units   int64
}

type utxoTransaction struct {
	id              string
	timestamp       int64
	inputs          []string
	outputs         []utxoOutput
	coinbase        bool
	truncatedInputs bool
}

// projectUTXO returns observed outputs and attributes a source only when all
// inputs resolve to one address. Mixed inputs leave the source unassigned.
func projectUTXO(chain, asset, addr string, tx utxoTransaction) ([]Transfer, bool) {
	var source string
	knownSource := len(tx.inputs) > 0 && !tx.truncatedInputs && !tx.coinbase
	subjectSpends := false
	for _, input := range tx.inputs {
		input = CanonicalAddress(input)
		if input == addr {
			subjectSpends = true
		}
		if source == "" {
			source = input
		}
		if input == "" || input != source {
			knownSource = false
		}
	}
	if !knownSource {
		source = ""
	}
	var transfers []Transfer
	observedSubjectOutput := false
	for index, output := range tx.outputs {
		recipient := CanonicalAddress(output.address)
		if recipient == "" || output.units <= 0 || recipient == source {
			continue
		}
		if recipient != addr && source != addr {
			continue
		}
		if recipient == addr && subjectSpends {
			continue
		}
		observedSubjectOutput = observedSubjectOutput || recipient == addr
		transfers = append(transfers, Transfer{
			TxID: tx.id, Chain: chain, From: source, To: recipient,
			Amount: float64(output.units) / utxoUnitsPerCoin, AmountExact: decimalUnits(strconv.FormatInt(output.units, 10), 8),
			Asset: asset, AssetID: "native",
			EventID: "vout:" + strconv.Itoa(index), Timestamp: tx.timestamp,
		})
	}
	return transfers, (subjectSpends || observedSubjectOutput) && !knownSource && !tx.coinbase
}

func utxoReadError(coverage Coverage) error {
	if coverage.Failed == 0 {
		return nil
	}
	return fmt.Errorf("UTXO history reads: %d/%d succeeded: %s", coverage.Succeeded, coverage.Attempted, coverage.Failures[0].Error)
}

func recordUTXOAmbiguity(coverage *Coverage, address, chain string, ambiguous int) {
	if ambiguous > 0 {
		coverage.Limits = append(coverage.Limits, ReadLimit{Address: address, Chain: chain, Source: "UTXO attribution",
			Detail: fmt.Sprintf("source or change could not be attributed for %d transaction(s)", ambiguous)})
	}
}
