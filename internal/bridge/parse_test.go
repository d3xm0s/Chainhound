package bridge

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// fixture - recorded provider response from testdata
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return body
}

// one - parse result that must hold exactly one transfer, normalized like a live answer
func one(t *testing.T, ts []Transfer, err error) Transfer {
	t.Helper()
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(ts) != 1 {
		t.Fatalf("parsed %d transfers, want 1", len(ts))
	}
	tr := ts[0]
	finalize(&tr, ProviderInfo{Key: "test", Name: "Test"})
	return tr
}

type wantLeg struct {
	chain, tx, addr, token string
	amount                 float64
	ts                     int64
}

func checkLeg(t *testing.T, side string, got Leg, want wantLeg) {
	t.Helper()
	if got.Chain != want.chain {
		t.Errorf("%s chain = %q, want %q", side, got.Chain, want.chain)
	}
	if got.TxHash != want.tx {
		t.Errorf("%s tx = %q, want %q", side, got.TxHash, want.tx)
	}
	if got.Address != want.addr {
		t.Errorf("%s address = %q, want %q", side, got.Address, want.addr)
	}
	if got.Token != want.token {
		t.Errorf("%s token = %q, want %q", side, got.Token, want.token)
	}
	if math.Abs(got.Amount-want.amount) > math.Abs(want.amount)*1e-9 {
		t.Errorf("%s amount = %v, want %v", side, got.Amount, want.amount)
	}
	if got.Timestamp != want.ts {
		t.Errorf("%s timestamp = %d, want %d", side, got.Timestamp, want.ts)
	}
}

func acrossFixtureMeta(t *testing.T) *acrossMeta {
	return &acrossMeta{
		tokens: parseAcrossTokens(fixture(t, "across_tokens.json")),
		chains: parseAcrossChains(fixture(t, "across_chains.json")),
	}
}

func TestParseAcross(t *testing.T) {
	meta := acrossFixtureMeta(t)
	ts, err := parseAcrossSingle(fixture(t, "across_deposit.json"), meta)
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted {
		t.Errorf("status = %q", tr.Status)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"polygon", "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2",
		"0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC", "WETH", 0.015059009054696818, 1795710820})
	checkLeg(t, "destination", tr.Dest, wantLeg{"ethereum", "0xa7c14f45e7ad1720fc1fe18b09ae30e58370105ab52fde9d6de0883e71e2084c",
		"0x3CDC87BABF7B4E5d4B39375BD7BaE5034b379bdB", "WETH", 0.014997878513340181, 1795710827})
	if tr.Source.AmountRaw != "15059009054696818" || tr.Source.AmountUSD < 25 || tr.Source.AmountUSD > 26 {
		t.Errorf("source valuation: raw %q usd %v", tr.Source.AmountRaw, tr.Source.AmountUSD)
	}
	if tr.Dest.TxURL != "https://etherscan.io/tx/"+tr.Dest.TxHash {
		t.Errorf("destination link = %q", tr.Dest.TxURL)
	}

	// without token metadata the amount must degrade to base units, never to a wrong number
	ts, err = parseAcrossSingle(fixture(t, "across_deposit.json"), nil)
	bare := one(t, ts, err)
	if bare.Source.Amount != 0 || bare.Source.Token != "" || bare.Source.AmountRaw != "15059009054696818" {
		t.Errorf("degraded leg: %+v", bare.Source)
	}

	// listings spell chain ids as numbers, single lookups as strings
	list, err := parseAcrossList(fixture(t, "across_list.json"), meta)
	if err != nil || len(list) == 0 {
		t.Fatalf("listing: %d transfers, err %v", len(list), err)
	}
	for _, l := range list {
		if l.Source.Chain == "" || l.Dest.Chain == "" || l.Source.TxHash == "" {
			t.Errorf("listing row lost its identity: %+v", l)
		}
	}
}

func TestParseAcrossMiss(t *testing.T) {
	ts, err := parseAcrossSingle([]byte(`{"pagination":{"currentIndex":0,"maxIndex":0}}`), nil)
	if err != nil || len(ts) != 0 {
		t.Errorf("empty answer: %v %v", ts, err)
	}
	if _, err := parseAcrossSingle([]byte(`<html>`), nil); err == nil {
		t.Error("a non-JSON body must be an error, not a miss")
	}
}

func TestParseLayerZero(t *testing.T) {
	ts, err := parseLayerZero(fixture(t, "layerzero_message.json"))
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted || tr.Protocol != "USDT0" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"polygon", "0xb531419a15d7f10058d4654f1e33c8bdf6f656f13ff885176afd6c55e670c4e4",
		"0x161537090510614db39d451c84916e7a111464bc", "USDT0", 27810.36, 1795711401})
	checkLeg(t, "destination", tr.Dest, wantLeg{"monad", "0xe9dd6919125f680f07a825ea085449fb2539f432019513ccb7fe2175f774c0d5",
		"0x161537090510614db39d451c84916e7a111464bc", "", 0, 1795711469})
	if tr.Note == "" {
		t.Error("a decoded recipient must be flagged as derived data")
	}
}

func TestParseWormhole(t *testing.T) {
	ts, err := parseWormhole(fixture(t, "wormhole_operation.json"))
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted || tr.Protocol != "Native Token Transfer" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"polygon", "0x54dff69ef33e199e6daa702588636efeeb886e6f8916391ab951eb8525f1d92f",
		"0xeF3DcdcF5878E419677634F1bC99978048E0d5F4", "BRZ", 1072.25337972, 1795706341})
	checkLeg(t, "destination", tr.Dest, wantLeg{"base", "0x44855bf84965b939965a86e35483dc21e85bfc06ff671bbcf412d1083f2d8c9f",
		"0xeF3DcdcF5878E419677634F1bC99978048E0d5F4", "", 0, 1795706349})

	ts, err = parseWormhole([]byte(`{"operations":[]}`))
	if err != nil || len(ts) != 0 {
		t.Errorf("empty listing: %v %v", ts, err)
	}
}

func TestParseDeBridge(t *testing.T) {
	chains := parseDeBridgeChains(fixture(t, "debridge_chains.json"))
	if chains[100000022].Original != 999 {
		t.Fatalf("chain table: %+v", chains[100000022])
	}

	// order details carry bare scalars
	var full dbOrder
	mustDecode(t, fixture(t, "debridge_order.json"), &full)
	tr := deBridgeTransfer(&full, chains)
	finalize(&tr, ProviderInfo{Key: "debridge", Name: "deBridge"})
	if tr.Status != StatusCompleted {
		t.Errorf("status = %q", tr.Status)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"solana", "3UTFrchGQ1FrdEuyL8D8JraAvxgoyLZRwbMTBLTJP5wugpPsKZFpzvzzQFVwcho2of1BnEj8MBRDYE666BpweDXB",
		"CVXQxQ6MtBCwcpKMsEZTwzMNqR7xHvoMNwsSqyNHndVr", "USDC", 18992.402342, 1795711654})
	checkLeg(t, "destination", tr.Dest, wantLeg{"tron", "119bda49b9224cdb1b672dd873a7e8d1e2fadf4fc826d340b6d9c0f86179e376",
		"TTYP1ZPMXxtVZ4s4uKtpaPekx81f7xRTSG", "USDT", 18962.787014, 1795711659})

	// listings wrap every scalar in an object
	var list dbList
	mustDecode(t, fixture(t, "debridge_list.json"), &list)
	if len(list.Orders) != 1 {
		t.Fatalf("listing holds %d orders", len(list.Orders))
	}
	row := deBridgeTransfer(&list.Orders[0], chains)
	finalize(&row, ProviderInfo{Key: "debridge", Name: "deBridge"})
	if row.Source.TxHash != tr.Source.TxHash || row.Source.Chain != "solana" || row.Dest.Chain != "tron" {
		t.Errorf("listing row: %+v", row)
	}
	if row.Source.Amount != tr.Source.Amount || string(list.Orders[0].OrderID) != string(full.OrderID) {
		t.Errorf("wrapped and bare scalars must decode alike: %v vs %v", row.Source.Amount, tr.Source.Amount)
	}
	if row.Dest.TxHash != "" || row.Dest.Address != "" {
		t.Errorf("listing rows have no destination details: %+v", row.Dest)
	}
}

func TestParseMayan(t *testing.T) {
	ts, err := parseMayanSwap(fixture(t, "mayan_swap.json"))
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted || tr.Protocol != "Swift V2" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"polygon", "0x43b5a6df961c0e98382782acb4a0e2b100a2edf62e92710c17ddc7625bc76e96",
		"0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC", "USDC", 4.451166, 1795711732})
	checkLeg(t, "destination", tr.Dest, wantLeg{"solana", "4aH4riX6cKSyfVt72UWxDEAd1qgyND2m5s6QVSc5GBMJMMgreMuFLugW5yLtxAxeYsuvv3AKoWbzsh4QgPJgCvuB",
		"DEtd3yEsfpd1m6PHfsCzaGdeU6sNYmXHBvXKZeMt3rdn", "USDC", 4.436204, 1795711737})

	list, err := parseMayanList(fixture(t, "mayan_list.json"))
	if err != nil || len(list) == 0 {
		t.Fatalf("listing: %d transfers, err %v", len(list), err)
	}
}

func TestParseCCTP(t *testing.T) {
	const burn = "0x4e6d4de786bf4f88c2baf8913d4ce09b15dbc8a5f58145ed306fc865224b3b41"
	ts, err := parseCCTP(fixture(t, "cctp_v2.json"), burn)
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted || tr.Protocol != "CCTP v2" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"base", burn, "0x1231deb6f5749ef6ce6943a275a1d3e7486f4eae", "USDC", 12.9987, 0})
	// the mint pays the burned amount minus the executed fee
	checkLeg(t, "destination", tr.Dest, wantLeg{"cctp:31", "0xf90306691387313a0a01cb3759f2ba7c38bcd2f253f2f11b398ead9e1d856f44",
		"0xd50b0f476c02986b3b038a664944dec9d9ed195b", "USDC", 12.997011, 0})
	if tr.Dest.ChainName != "Pharos" {
		t.Errorf("destination name = %q", tr.Dest.ChainName)
	}

	ts, err = parseCCTP(fixture(t, "cctp_v1.json"), "")
	v1 := one(t, ts, err)
	if v1.Protocol != "CCTP v1" || v1.Source.Chain != "ethereum" || v1.Dest.Chain != "solana" || v1.Source.Amount != 1000 {
		t.Errorf("legacy message: %+v", v1)
	}
	if v1.Dest.Address != "3674akrPapKFuX6yNYmypZYEQi9Xe5rwYAw8miZisSHE" || v1.Note == "" {
		t.Errorf("solana recipient must be kept and explained: %q %q", v1.Dest.Address, v1.Note)
	}

	ts, err = parseCCTP(fixture(t, "cctp_solana.json"), "")
	sol := one(t, ts, err)
	if sol.Source.Chain != "solana" || sol.Source.Token != "USDC" || sol.Dest.Chain != "ethereum" {
		t.Errorf("solana burn: %+v", sol)
	}
	if sol.Dest.AmountRaw != "287526379" {
		t.Errorf("mint amount = %q", sol.Dest.AmountRaw)
	}
}

func TestParseCCTPUnknownToken(t *testing.T) {
	body := []byte(`{"messages":[{"cctpVersion":2,"status":"pending_confirmations","decodedMessage":{"sourceDomain":"0","destinationDomain":"6",
		"decodedMessageBody":{"burnToken":"0x00000000000000000000000000000000000000aa","mintRecipient":"0x00000000000000000000000000000000000000bb","amount":"5000","messageSender":"0x00000000000000000000000000000000000000cc"}}}]}`)
	ts, err := parseCCTP(body, hashA)
	tr := one(t, ts, err)
	if tr.Source.Token != "" || tr.Source.Amount != 0 || tr.Source.AmountRaw != "5000" {
		t.Errorf("an unknown burn token must stay in base units: %+v", tr.Source)
	}
	if tr.Status != StatusPending || tr.Dest.TxHash != "" {
		t.Errorf("unattested transfer: %+v", tr)
	}
}

func TestParseLiFi(t *testing.T) {
	var s liFiStatus
	mustDecode(t, fixture(t, "lifi_status.json"), &s)
	raw, ok := liFiTransfer(&s)
	if !ok {
		t.Fatal("status document rejected")
	}
	tr := one(t, []Transfer{raw}, nil)
	if tr.Status != StatusCompleted || tr.Protocol != "polymer" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"base", "0x4e6d4de786bf4f88c2baf8913d4ce09b15dbc8a5f58145ed306fc865224b3b41",
		"0xd50b0f476c02986b3b038a664944dec9d9ed195b", "USDC", 12.9987, 1795710958})
	checkLeg(t, "destination", tr.Dest, wantLeg{"evm:1672", "0xf90306691387313a0a01cb3759f2ba7c38bcd2f253f2f11b398ead9e1d856f44",
		"0xd50b0f476c02986b3b038a664944dec9d9ed195b", "USDC", 12.997011, 1795710966})
	if tr.Dest.TxURL == "" || tr.Source.TxURL != "https://basescan.org/tx/"+tr.Source.TxHash {
		t.Errorf("links: %q %q", tr.Source.TxURL, tr.Dest.TxURL)
	}
	if tr.ExplorerURL == "" {
		t.Error("aggregator explorer link dropped")
	}

	if _, ok := liFiTransfer(&liFiStatus{Status: "NOT_FOUND"}); ok {
		t.Error("NOT_FOUND is a miss")
	}
}

func TestParseSocket(t *testing.T) {
	const src = "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2"
	const dst = "0xa7c14f45e7ad1720fc1fe18b09ae30e58370105ab52fde9d6de0883e71e2084c"
	ts, err := parseSocket(fixture(t, "socket_tx.json"), dst)
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted || tr.Protocol != "across" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"polygon", src, "0x1daf9835b5e99244a484bde9702d1e3e1b58264a", "WETH", 0.015059009054696818, 1795710820})
	checkLeg(t, "destination", tr.Dest, wantLeg{"ethereum", dst, "0x3cdc87babf7b4e5d4b39375bd7bae5034b379bdb", "ETH", 0.014997878513340181, 1795710827})

	// the index returns placeholder rows for hashes it never observed
	ts, err = parseSocket(fixture(t, "socket_placeholder.json"), "0x1111111111111111111111111111111111111111111111111111111111111111")
	if err != nil || len(ts) != 0 {
		t.Errorf("placeholder row accepted: %+v %v", ts, err)
	}
	// and rows of other transactions for hashes it matches loosely
	ts, err = parseSocket(fixture(t, "socket_tx.json"), hashC)
	if err != nil || len(ts) != 0 {
		t.Errorf("foreign row accepted: %+v %v", ts, err)
	}

	ts, err = parseSocket(fixture(t, "socket_solana_dest.json"), "4aH4riX6cKSyfVt72UWxDEAd1qgyND2m5s6QVSc5GBMJMMgreMuFLugW5yLtxAxeYsuvv3AKoWbzsh4QgPJgCvuB")
	sol := one(t, ts, err)
	if sol.Dest.Chain != "solana" || sol.Source.Chain != "polygon" || sol.Protocol != "mayan" {
		t.Errorf("solana destination: %+v", sol)
	}
}

func TestParseMidgard(t *testing.T) {
	ts, err := parseMidgard(fixture(t, "midgard_actions.json"), "thorchain", "THORChain", "https://thorchain.net/tx/")
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted || tr.Protocol != "Streaming swap" {
		t.Errorf("status %q protocol %q", tr.Status, tr.Protocol)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"tron", "116faec560a982d76d75ad9ad6772a294feb86867631c9896cb463a47f94a8b3",
		"TYrq163JUbzpfgDFWemSx1mzYPcGqLVLvi", "USDT", 5, 1795712180})
	// the affiliate cut is skipped, the payout with an external transaction wins
	checkLeg(t, "destination", tr.Dest, wantLeg{"tron", "d329937896b0d84bef55494eedb73fc3a5ecf54079cac423053b1776f11cd3fd",
		"TYrq163JUbzpfgDFWemSx1mzYPcGqLVLvi", "TRX", 14.992769, 0})
	if tr.ExplorerURL != "https://thorchain.net/tx/116FAEC560A982D76D75AD9AD6772A294FEB86867631C9896CB463A47F94A8B3" {
		t.Errorf("explorer link = %q", tr.ExplorerURL)
	}
}

func TestParseMidgardLedgerAssets(t *testing.T) {
	body := []byte(`{"actions":[{"date":"1795712180353187917","type":"swap","status":"success",
		"in":[{"address":"thor1g3mlm0r5xtv8e4z2yu66gpuefpslfyn799e8ya","coins":[{"amount":"5125882975","asset":"ETH~USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7"}],"txID":"000009BC673B86CF218EC6D43D3281B381E3327D671CBAE20C085CF196D1A9D3"}],
		"out":[{"address":"0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC","coins":[{"amount":"8031141","asset":"ETH.ETH"}],"txID":"40A95E11F9FD86CF218EC6D43D3281B381E3327D671CBAE20C085CF196D1A9D3"}]},
		{"type":"addLiquidity","status":"success","in":[{"address":"x","coins":[],"txID":"AA"}],"out":[]}]}`)
	ts, err := parseMidgard(body, "thorchain", "THORChain", "https://thorchain.net/tx/")
	tr := one(t, ts, err)
	if tr.Source.Chain != "thorchain" || tr.Source.Token != "USDT" || tr.Source.Amount != 51.25882975 {
		t.Errorf("trade asset must stay on the network ledger: %+v", tr.Source)
	}
	if tr.Source.TxHash != "000009BC673B86CF218EC6D43D3281B381E3327D671CBAE20C085CF196D1A9D3" {
		t.Errorf("ledger transaction id = %q", tr.Source.TxHash)
	}
	if tr.Dest.Chain != "ethereum" || tr.Dest.TxHash != "0x40a95e11f9fd86cf218ec6d43d3281b381e3327d671cbae20c085cf196d1a9d3" || tr.Dest.Amount != 0.08031141 {
		t.Errorf("native payout: %+v", tr.Dest)
	}
}

func TestParseChainflip(t *testing.T) {
	ts, err := parseChainflip(fixture(t, "chainflip_swap.json"))
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted {
		t.Errorf("status = %q", tr.Status)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"solana", "5ADewPpBKEwYtADf2CcD4viTe4Tcvhg21NnkeabYQiR3WzyPkuvJcBNrGn5rp8hsni7Pnm8o42rmnuyt4sKei4oy",
		"", "USDC", 374.160444, 1794862752})
	checkLeg(t, "destination", tr.Dest, wantLeg{"ethereum", "0xe1130cbd92d67bfd784fb538e71c65f3056ab182c59e49d8880d0d809a9655ff",
		"0x1a5a1f933c2763d2169414a23c596fad83c4e81c", "USDT", 373.754353, 1794862956})
	if tr.ExplorerURL != "https://scan.chainflip.io/swaps/2100002" || tr.Note == "" {
		t.Errorf("explorer %q note %q", tr.ExplorerURL, tr.Note)
	}

	// a swap that has not seen its deposit yet names no transaction
	ts, err = parseChainflip([]byte(`{"state":"WAITING","swapId":"1","srcAsset":"ETH","srcChain":"Ethereum"}`))
	if err != nil || len(ts) != 0 {
		t.Errorf("open channel: %+v %v", ts, err)
	}
}

func TestParseSymbiosis(t *testing.T) {
	ts, err := parseSymbiosis(fixture(t, "symbiosis_records.json"))
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted {
		t.Errorf("status = %q", tr.Status)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"polygon", "0x5536acfb675b7eedb737b3bbfde0a3e545fdc1023f7e666054c8da52e531f2ff",
		"0x2cc1A30a620C2EcF3EA488B11F858c626AcF5C7A", "USDC", 2505, 1795712368})
	checkLeg(t, "destination", tr.Dest, wantLeg{"tron", "da64ac17969126abc4b9e69705f4b981f0e09642cd80750a8c042879a8dac1c7",
		"TN23uQbHNwB4wudUnwomQpDht5KLxGQ34P", "USDT", 2501.726656, 1795712435})
	if tr.Dest.TokenAddr != "" {
		t.Errorf("hex form of a tron token must not be shown as its address: %q", tr.Dest.TokenAddr)
	}
}

func TestParseAxelar(t *testing.T) {
	ts, err := parseAxelar(fixture(t, "axelar_gmp.json"))
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted {
		t.Errorf("status = %q", tr.Status)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"ethereum", "0xb57bc80c22b45e3f0a428bf6cba7a4f2bdbe61d4201e924f3f4ee8ba86308384",
		"0xf8db1ee1be12b28aa12477fc66b296dccfa66609", "", 0, 1795711703})
	checkLeg(t, "destination", tr.Dest, wantLeg{"immutable", "0x89897af82e6733a1f58c0e8130973767fbed39a5449c0a7b451c14ff879d6e02",
		"0x4f49B53928A71E553bB1B0F66a5BcB54Fd4E8932", "", 0, 1795712527})
	if tr.Dest.ChainName != "Immutable" || tr.Note == "" {
		t.Errorf("unknown chain keeps provider naming, contract recipients are flagged: %q %q", tr.Dest.ChainName, tr.Note)
	}
}

func TestParseRelay(t *testing.T) {
	const id = "0x1795710825fa1b6a76a1ca9cfdd8bbc4996dcc212f71dd03e9c4177e7a6e29c4"
	ts, err := parseRelay(fixture(t, "relay_status.json"), id)
	tr := one(t, ts, err)
	if tr.Status != StatusCompleted {
		t.Errorf("status = %q", tr.Status)
	}
	checkLeg(t, "source", tr.Source, wantLeg{"hyperliquid-core", "0x8e6bbb34c2693fbe8fe50449a6be490203c1001a5d6c5e9032346687816d19a9", "", "", 0, 0})
	checkLeg(t, "destination", tr.Dest, wantLeg{"solana", "28qmYzMuYp6AH9JcMt6b458Wakf1M1fTw7kyFGK5bGpdFB9RiJjmS8c2v4EzkRC8aUE9GHLpir29nMgEuzYYMeEz", "", "", 0, 1795710840})

	ts, err = parseRelay([]byte(`{"status":"unknown","revertReason":null}`), id)
	if err != nil || len(ts) != 0 {
		t.Errorf("unknown request: %+v %v", ts, err)
	}
}

// TestParsersSurviveGarbage - no provider answer may crash the resolver
func TestParsersSurviveGarbage(t *testing.T) {
	bodies := [][]byte{
		nil, []byte(``), []byte(`null`), []byte(`[]`), []byte(`{}`), []byte(`"text"`), []byte(`42`),
		[]byte(`{"data":null,"operations":null,"messages":null,"actions":null,"records":null,"result":null}`),
		[]byte(`{"data":[{}],"operations":[{}],"messages":[{}],"actions":[{}],"records":[{}],"result":[{}]}`),
		[]byte(`{"data":[null],"operations":[null],"messages":[null],"actions":[null],"records":[null],"result":[null]}`),
		[]byte(`{"deposit":{"originChainId":{"x":1},"inputAmount":[1,2]},"sending":{"token":null},"in":"x"}`),
		[]byte(`{"actions":[{"type":"swap","in":[{"coins":null}],"out":[null]}]}`),
		[]byte(`<html><body>502 Bad Gateway</body></html>`),
	}
	parsers := map[string]func([]byte) ([]Transfer, error){
		"across single": func(b []byte) ([]Transfer, error) { return parseAcrossSingle(b, nil) },
		"across list":   func(b []byte) ([]Transfer, error) { return parseAcrossList(b, nil) },
		"layerzero":     parseLayerZero,
		"wormhole":      parseWormhole,
		"mayan swap":    parseMayanSwap,
		"mayan list":    parseMayanList,
		"cctp":          func(b []byte) ([]Transfer, error) { return parseCCTP(b, hashA) },
		"lifi list":     parseLiFiList,
		"socket":        func(b []byte) ([]Transfer, error) { return parseSocket(b, hashA) },
		"midgard": func(b []byte) ([]Transfer, error) {
			return parseMidgard(b, "thorchain", "THORChain", "https://thorchain.net/tx/")
		},
		"chainflip": parseChainflip,
		"symbiosis": parseSymbiosis,
		"axelar":    parseAxelar,
		"relay":     func(b []byte) ([]Transfer, error) { return parseRelay(b, hashA) },
	}
	for name, parse := range parsers {
		for i, body := range bodies {
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s panicked on body %d: %v", name, i, r)
					}
				}()
				ts, _ := parse(body)
				for k := range ts {
					finalize(&ts[k], ProviderInfo{Key: "x", Name: "X"})
				}
			}()
		}
	}
	parseAcrossTokens([]byte(`{`))
	parseAcrossChains(nil)
	parseDeBridgeChains([]byte(`[]`))
}

func mustDecode(t *testing.T, body []byte, out any) {
	t.Helper()
	if err := jsonUnmarshal(body, out); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func jsonUnmarshal(body []byte, out any) error { return json.Unmarshal(body, out) }
