package chains

import (
	"encoding/json"
	"fmt"
	"strconv"
)

const (
	solSystemProgram = "11111111111111111111111111111111"
	solTokenProgram  = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"
	solToken2022     = "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb"
)

type solTokenAmount struct {
	Amount   string `json:"amount"`
	Decimals uint8  `json:"decimals"`
}

type solTokenBalance struct {
	AccountIndex  int            `json:"accountIndex"`
	Mint          string         `json:"mint"`
	Owner         string         `json:"owner"`
	UITokenAmount solTokenAmount `json:"uiTokenAmount"`
}

type solInstruction struct {
	ProgramID string          `json:"programId"`
	Parsed    json.RawMessage `json:"parsed"`
}

type solTransferInstruction struct {
	Type string `json:"type"`
	Info struct {
		Source      string          `json:"source"`
		Destination string          `json:"destination"`
		Lamports    uint64          `json:"lamports"`
		Mint        string          `json:"mint"`
		Amount      string          `json:"amount"`
		TokenAmount *solTokenAmount `json:"tokenAmount"`
	} `json:"info"`
}

type solTransaction struct {
	BlockTime int64 `json:"blockTime"`
	Meta      *struct {
		Err               any               `json:"err"`
		PreTokenBalances  []solTokenBalance `json:"preTokenBalances"`
		PostTokenBalances []solTokenBalance `json:"postTokenBalances"`
		InnerInstructions []struct {
			Index        int              `json:"index"`
			Instructions []solInstruction `json:"instructions"`
		} `json:"innerInstructions"`
	} `json:"meta"`
	Transaction struct {
		Signatures []string `json:"signatures"`
		Message    struct {
			AccountKeys []struct {
				Pubkey string `json:"pubkey"`
			} `json:"accountKeys"`
			Instructions []solInstruction `json:"instructions"`
		} `json:"message"`
	} `json:"transaction"`
}

func solTransfersFromTx(subject, signature string, tx *solTransaction) []Transfer {
	if tx.Meta == nil || tx.Meta.Err != nil {
		return nil
	}
	message := tx.Transaction.Message
	type tokenAccount struct {
		owner, mint string
		decimals    uint8
		ambiguous   bool
	}
	tokenAccounts := make(map[string]tokenAccount)
	for _, part := range [][]solTokenBalance{tx.Meta.PreTokenBalances, tx.Meta.PostTokenBalances} {
		for _, balance := range part {
			if balance.AccountIndex < 0 || balance.AccountIndex >= len(message.AccountKeys) {
				continue
			}
			account := message.AccountKeys[balance.AccountIndex].Pubkey
			metadata := tokenAccount{owner: balance.Owner, mint: balance.Mint, decimals: balance.UITokenAmount.Decimals}
			if previous, ok := tokenAccounts[account]; ok {
				metadata.ambiguous = previous.ambiguous || previous.mint != metadata.mint ||
					(previous.owner != "" && metadata.owner != "" && previous.owner != metadata.owner)
				if metadata.owner == "" {
					metadata.owner = previous.owner
				}
			}
			tokenAccounts[account] = metadata
		}
	}
	var transfers []Transfer
	record := func(instruction solInstruction, eventID string) {
		switch instruction.ProgramID {
		case solSystemProgram, solTokenProgram, solToken2022:
		default:
			return
		}
		var parsed solTransferInstruction
		if err := json.Unmarshal(instruction.Parsed, &parsed); err != nil {
			return
		}
		info := parsed.Info
		if info.Source == "" || info.Destination == "" {
			return
		}

		transfer := Transfer{
			TxID: signature, Chain: "solana", EventID: eventID,
			From: info.Source, To: info.Destination, Timestamp: tx.BlockTime,
		}
		switch instruction.ProgramID {
		case solSystemProgram:
			if parsed.Type != "transfer" && parsed.Type != "transferWithSeed" {
				return
			}
			transfer.Asset, transfer.AssetID = "SOL", "native"
			transfer.Amount, transfer.AmountExact, _ = exactAmount(strconv.FormatUint(info.Lamports, 10), 9)
		case solTokenProgram, solToken2022:
			if parsed.Type != "transfer" && parsed.Type != "transferChecked" {
				return
			}
			source, destination := tokenAccounts[info.Source], tokenAccounts[info.Destination]
			mint := info.Mint
			units := info.TokenAmount
			if units == nil {
				var account tokenAccount
				if !source.ambiguous && source.mint != "" {
					account = source
				} else if !destination.ambiguous && destination.mint != "" {
					account = destination
				}
				mint = account.mint
				units = &solTokenAmount{Amount: info.Amount, Decimals: account.decimals}
			}
			if mint == "" {
				return
			}
			amount, exact, ok := exactAmount(units.Amount, int(units.Decimals))
			if !ok {
				return
			}
			transfer.Asset, transfer.AssetID = shortMint(mint), mint
			transfer.Amount, transfer.AmountExact = amount, exact
			if info.Source != subject && source.mint == mint && source.owner != "" && !source.ambiguous {
				transfer.From = source.owner
			}
			if info.Destination != subject && destination.mint == mint && destination.owner != "" && !destination.ambiguous {
				transfer.To = destination.owner
			}
		}
		if transfer.Amount > 0 && (transfer.From == subject || transfer.To == subject) {
			transfers = append(transfers, transfer)
		}
	}
	for i, instruction := range message.Instructions {
		record(instruction, fmt.Sprintf("instruction:%d", i))
	}
	for _, group := range tx.Meta.InnerInstructions {
		for i, instruction := range group.Instructions {
			record(instruction, fmt.Sprintf("instruction:%d:inner:%d", group.Index, i))
		}
	}
	return transfers
}

func shortMint(mint string) string {
	switch mint {
	case "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v":
		return "USDC"
	case "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB":
		return "USDT"
	}
	if len(mint) > 8 {
		return mint[:4] + ".." + mint[len(mint)-4:]
	}
	return mint
}
