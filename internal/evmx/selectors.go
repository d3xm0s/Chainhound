package evmx

import "strings"

// signatures - canonical function signatures the decoder can name. Selectors
// are derived from these strings with keccak256 at start-up, so a name can
// only ever be attached to the selector its signature really hashes to.
var signatures = []string{
	// fungible and non-fungible token standards
	"transfer(address,uint256)",
	"transferFrom(address,address,uint256)",
	"approve(address,uint256)",
	"increaseAllowance(address,uint256)",
	"decreaseAllowance(address,uint256)",
	"permit(address,address,uint256,uint256,uint8,bytes32,bytes32)",
	"mint(address,uint256)",
	"burn(uint256)",
	"burnFrom(address,uint256)",
	"safeTransferFrom(address,address,uint256)",
	"safeTransferFrom(address,address,uint256,bytes)",
	"safeTransferFrom(address,address,uint256,uint256,bytes)",
	"safeBatchTransferFrom(address,address,uint256[],uint256[],bytes)",
	"setApprovalForAll(address,bool)",

	// wrapped native assets and vaults
	"deposit()",
	"withdraw(uint256)",
	"withdraw()",
	"deposit(uint256)",
	"deposit(uint256,address)",
	"withdraw(uint256,address,address)",
	"redeem(uint256,address,address)",
	"mint(uint256,address)",
	"stake(uint256)",
	"unstake(uint256)",
	"claim()",
	"submit(address)",

	// batching, smart accounts and payout helpers
	"multicall(bytes[])",
	"multicall(uint256,bytes[])",
	"multicall(bytes32,bytes[])",
	"aggregate((address,bytes)[])",
	"aggregate3((address,bool,bytes)[])",
	"aggregate3Value((address,bool,uint256,bytes)[])",
	"tryAggregate(bool,(address,bytes)[])",
	"execute(bytes,bytes[],uint256)",
	"execute(bytes,bytes[])",
	"execute(address,uint256,bytes)",
	"executeBatch(address[],uint256[],bytes[])",
	"execTransaction(address,uint256,bytes,uint8,uint256,uint256,uint256,address,address,bytes)",
	"disperseEther(address[],uint256[])",
	"disperseToken(address,address[],uint256[])",
	"disperseTokenSimple(address,address[],uint256[])",

	// constant product routers
	"swapExactTokensForTokens(uint256,uint256,address[],address,uint256)",
	"swapTokensForExactTokens(uint256,uint256,address[],address,uint256)",
	"swapExactETHForTokens(uint256,address[],address,uint256)",
	"swapTokensForExactETH(uint256,uint256,address[],address,uint256)",
	"swapExactTokensForETH(uint256,uint256,address[],address,uint256)",
	"swapETHForExactTokens(uint256,address[],address,uint256)",
	"swapExactTokensForTokensSupportingFeeOnTransferTokens(uint256,uint256,address[],address,uint256)",
	"swapExactETHForTokensSupportingFeeOnTransferTokens(uint256,address[],address,uint256)",
	"swapExactTokensForETHSupportingFeeOnTransferTokens(uint256,uint256,address[],address,uint256)",
	"addLiquidity(address,address,uint256,uint256,uint256,uint256,address,uint256)",
	"addLiquidityETH(address,uint256,uint256,uint256,address,uint256)",
	"removeLiquidity(address,address,uint256,uint256,uint256,address,uint256)",
	"removeLiquidityETH(address,uint256,uint256,uint256,address,uint256)",

	// concentrated liquidity routers, with and without a deadline field
	"exactInputSingle((address,address,uint24,address,uint256,uint256,uint256,uint160))",
	"exactInput((bytes,address,uint256,uint256,uint256))",
	"exactOutputSingle((address,address,uint24,address,uint256,uint256,uint256,uint160))",
	"exactOutput((bytes,address,uint256,uint256,uint256))",
	"exactInputSingle((address,address,uint24,address,uint256,uint256,uint160))",
	"exactInput((bytes,address,uint256,uint256))",
	"exactOutputSingle((address,address,uint24,address,uint256,uint256,uint160))",
	"exactOutput((bytes,address,uint256,uint256))",

	// lending pools
	"supply(address,uint256,address,uint16)",
	"withdraw(address,uint256,address)",
	"borrow(address,uint256,uint256,uint16,address)",
	"repay(address,uint256,uint256,address)",

	// fixed denomination mixer pools and their router
	"deposit(bytes32)",
	"withdraw(bytes,bytes32,bytes32,address,address,uint256,uint256)",
	"deposit(address,bytes32,bytes)",
	"withdraw(address,bytes,bytes32,bytes32,address,address,uint256,uint256)",

	// bridge entry points
	"depositForBurn(uint256,uint32,bytes32,address)",
	"depositForBurn(uint256,uint32,bytes32,address,bytes32,uint256,uint32)",
	"depositForBurnWithCaller(uint256,uint32,bytes32,address,bytes32)",
	"receiveMessage(bytes,bytes)",
	"depositV3(address,address,address,address,uint256,uint256,uint256,address,uint32,uint32,uint32,bytes)",
	"deposit(bytes32,bytes32,bytes32,bytes32,uint256,uint256,uint256,bytes32,uint32,uint32,uint32,bytes)",
	"send((uint32,bytes32,uint256,uint256,bytes,bytes,bytes),(uint256,uint256),address)",
	"swap(uint16,uint256,uint256,address,uint256,uint256,(uint256,uint256,bytes),bytes,bytes)",
	"swapETH(uint16,address,bytes,uint256,uint256)",
	"transferTokens(address,uint256,uint16,bytes32,uint256,uint32)",
	"wrapAndTransferETH(uint16,bytes32,uint256,uint32)",
	"completeTransfer(bytes)",
	"depositETH(uint32,bytes)",
	"depositETHTo(address,uint32,bytes)",
	"bridgeETH(uint32,bytes)",
	"bridgeETHTo(address,uint32,bytes)",
	"depositERC20(address,address,uint256,uint32,bytes)",
	"depositERC20To(address,address,address,uint256,uint32,bytes)",
	"bridgeERC20(address,address,uint256,uint32,bytes)",
	"bridgeERC20To(address,address,address,uint256,uint32,bytes)",
	"depositTransaction(address,uint256,uint64,bool,bytes)",
	"withdraw(address,uint256,uint32,bytes)",
	"depositEth()",
	"outboundTransfer(address,address,uint256,uint256,uint256,bytes)",
	"depositEtherFor(address)",
	"depositFor(address,address,bytes)",
	"depositWithExpiry(address,address,uint256,string,uint256)",
	"deposit(address,address,uint256,string)",
	"sendToL2(uint256,address,uint256,uint256,uint256,address,uint256)",
	"xcall(uint32,address,address,address,uint256,uint256,bytes)",
}

// methods - selector -> canonical signature
var methods = func() map[string]string {
	m := make(map[string]string, len(signatures))
	for _, sig := range signatures {
		m[selectorOf(sig)] = sig
	}
	return m
}()

// MethodSignature - canonical signature behind a 4-byte selector, empty when unknown
func MethodSignature(selector string) string {
	return methods[strings.ToLower(selector)]
}

// MethodName - bare function name behind a 4-byte selector, empty when unknown
func MethodName(selector string) string {
	sig := MethodSignature(selector)
	if i := strings.IndexByte(sig, '('); i > 0 {
		return sig[:i]
	}
	return ""
}

// SelectorOf - the 4-byte selector of calldata, empty for a plain value transfer
func SelectorOf(input string) string {
	in := trim0x(input)
	if len(in) < 8 {
		return ""
	}
	for i := 0; i < 8; i++ {
		c := in[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return ""
		}
	}
	return "0x" + strings.ToLower(in[:8])
}
