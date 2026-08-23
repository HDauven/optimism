package contracts

import (
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"sort"

	"github.com/ethereum-optimism/optimism/op-challenger/game/fault/contracts/gameargs"
	"github.com/ethereum-optimism/optimism/op-challenger/game/fault/contracts/metrics"
	gameTypes "github.com/ethereum-optimism/optimism/op-challenger/game/types"
	"github.com/ethereum-optimism/optimism/op-service/bigs"
	"github.com/ethereum-optimism/optimism/op-service/sources/batching"
	"github.com/ethereum-optimism/optimism/op-service/sources/batching/rpcblock"
	"github.com/ethereum-optimism/optimism/op-service/txmgr"
	"github.com/ethereum-optimism/optimism/packages/contracts-bedrock/snapshots"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	methodGameCount       = "gameCount"
	methodGameAtIndex     = "gameAtIndex"
	methodFindLatestGames = "findLatestGames"
	methodGameImpls       = "gameImpls"
	methodGameArgs        = "gameArgs"
	methodInitBonds       = "initBonds"
	methodCreateGame      = "create"
	methodGames           = "games"

	eventDisputeGameCreated = "DisputeGameCreated"
)

var (
	ErrEventNotFound = errors.New("event not found")
)

//go:embed abis/DisputeGameFactory-1.2.0.json
var disputeGameFactoryAbi120 []byte

type gameArgsFunc func(ctx context.Context, caller *batching.MultiCaller, block rpcblock.Block, contract *batching.BoundContract, gameType gameTypes.GameType) ([]byte, error)

func getGameArgsLatest(ctx context.Context, caller *batching.MultiCaller, block rpcblock.Block, contract *batching.BoundContract, gameType gameTypes.GameType) ([]byte, error) {
	result, err := caller.SingleCall(ctx, block, contract.Call(methodGameArgs, gameType))
	if err != nil {
		return nil, fmt.Errorf("failed to get game args: %w", err)
	}
	return result.GetBytes(0), nil
}

func getGameArgsNoOp(_ context.Context, _ *batching.MultiCaller, _ rpcblock.Block, _ *batching.BoundContract, _ gameTypes.GameType) ([]byte, error) {
	return nil, nil
}

type DisputeGameFactoryContract struct {
	metrics               metrics.ContractMetricer
	multiCaller           *batching.MultiCaller
	contract              *batching.BoundContract
	abi                   *abi.ABI
	gameTypes             []gameTypes.GameType
	gameDiscoveryPageSize uint64

	// getGameArgs supports the gameArgs call to the contract which is only supported from v1.3.0 onwards
	getGameArgs gameArgsFunc
}

type gameSearchResult struct {
	Index     *big.Int
	Metadata  [32]byte
	Timestamp uint64
	RootClaim [32]byte
	ExtraData []byte
}

func NewDisputeGameFactoryContract(ctx context.Context, m metrics.ContractMetricer, addr common.Address, caller *batching.MultiCaller) (*DisputeGameFactoryContract, error) {
	return NewDisputeGameFactoryContractWithSearch(ctx, m, addr, caller, nil, 0)
}

func NewDisputeGameFactoryContractWithSearch(
	ctx context.Context,
	m metrics.ContractMetricer,
	addr common.Address,
	caller *batching.MultiCaller,
	configuredGameTypes []gameTypes.GameType,
	pageSize uint64,
) (*DisputeGameFactoryContract, error) {
	factoryAbi := snapshots.LoadDisputeGameFactoryABI()

	var builder VersionedBuilder[*DisputeGameFactoryContract]
	preGameArgsFactory := func() (*DisputeGameFactoryContract, error) {
		legacyAbi := mustParseAbi(disputeGameFactoryAbi120)
		return newDisputeGameFactoryContract(m, addr, caller, legacyAbi, getGameArgsNoOp, configuredGameTypes, pageSize), nil
	}
	builder.AddVersion(1, 0, preGameArgsFactory)
	builder.AddVersion(1, 1, preGameArgsFactory)
	builder.AddVersion(1, 2, preGameArgsFactory)
	return builder.Build(ctx, caller, factoryAbi, addr, func() (*DisputeGameFactoryContract, error) {
		return newDisputeGameFactoryContract(m, addr, caller, factoryAbi, getGameArgsLatest, configuredGameTypes, pageSize), nil
	})
}

func newDisputeGameFactoryContract(
	m metrics.ContractMetricer,
	addr common.Address,
	caller *batching.MultiCaller,
	factoryAbi *abi.ABI,
	getGameArgs gameArgsFunc,
	configuredGameTypes []gameTypes.GameType,
	pageSize uint64,
) *DisputeGameFactoryContract {
	return &DisputeGameFactoryContract{
		metrics:               m,
		multiCaller:           caller,
		contract:              batching.NewBoundContract(factoryAbi, addr),
		abi:                   factoryAbi,
		getGameArgs:           getGameArgs,
		gameTypes:             append([]gameTypes.GameType(nil), configuredGameTypes...),
		gameDiscoveryPageSize: pageSize,
	}
}

func (f *DisputeGameFactoryContract) GetGameFromParameters(ctx context.Context, gameType uint32, outputRoot common.Hash, l2BlockNum uint64) (common.Address, error) {
	defer f.metrics.StartContractRequest("GetGameFromParameters")()
	result, err := f.multiCaller.SingleCall(ctx, rpcblock.Latest, f.contract.Call(methodGames, gameType, outputRoot, common.BigToHash(big.NewInt(int64(l2BlockNum))).Bytes()))
	if err != nil {
		return common.Address{}, fmt.Errorf("failed to fetch game from parameters: %w", err)
	}
	return result.GetAddress(0), nil
}

func (f *DisputeGameFactoryContract) GetGameCount(ctx context.Context, blockHash common.Hash) (uint64, error) {
	defer f.metrics.StartContractRequest("GetGameCount")()
	result, err := f.multiCaller.SingleCall(ctx, rpcblock.ByHash(blockHash), f.contract.Call(methodGameCount))
	if err != nil {
		return 0, fmt.Errorf("failed to load game count: %w", err)
	}
	return bigs.Uint64Strict(result.GetBigInt(0)), nil
}

func (f *DisputeGameFactoryContract) GetGame(ctx context.Context, idx uint64, block rpcblock.Block) (gameTypes.GameMetadata, error) {
	defer f.metrics.StartContractRequest("GetGame")()
	result, err := f.multiCaller.SingleCall(ctx, block, f.contract.Call(methodGameAtIndex, new(big.Int).SetUint64(idx)))
	if err != nil {
		return gameTypes.GameMetadata{}, fmt.Errorf("failed to load game %v: %w", idx, err)
	}
	return f.decodeGame(idx, result), nil
}

func (f *DisputeGameFactoryContract) GetGameStatus(ctx context.Context, idx uint64) (gameTypes.GameStatus, error) {
	defer f.metrics.StartContractRequest("GetGameStatus")()
	game, err := f.GetGame(ctx, idx, rpcblock.Latest)
	if err != nil {
		return 0, fmt.Errorf("failed to load game status: %w", err)
	}

	gameContract, err := NewDisputeGameContract(ctx, f.metrics, f.multiCaller, gameTypes.GameType(game.GameType), game.Proxy)
	if err != nil {
		return 0, fmt.Errorf("failed to create contract bindings for game %s: %w", game.Proxy, err)
	}
	return gameContract.GetStatus(ctx)
}

func (f *DisputeGameFactoryContract) getGameImpl(ctx context.Context, gameType gameTypes.GameType) (common.Address, error) {
	defer f.metrics.StartContractRequest("GetGameImpl")()
	result, err := f.multiCaller.SingleCall(ctx, rpcblock.Latest, f.contract.Call(methodGameImpls, gameType))
	if err != nil {
		return common.Address{}, fmt.Errorf("failed to load game impl for type %v: %w", gameType, err)
	}
	return result.GetAddress(0), nil
}

func (f *DisputeGameFactoryContract) HasGameImpl(ctx context.Context, gameType gameTypes.GameType) (bool, error) {
	impl, err := f.getGameImpl(ctx, gameType)
	if err != nil {
		return false, err
	}
	return impl != (common.Address{}), nil
}

func (f *DisputeGameFactoryContract) GetGameVm(ctx context.Context, gameType gameTypes.GameType) (*VMContract, error) {
	defer f.metrics.StartContractRequest("GetGameVm")()
	gameArgs, err := f.getGameArgs(ctx, f.multiCaller, rpcblock.Latest, f.contract, gameType)
	if err != nil {
		return nil, err
	}
	if len(gameArgs) == 0 {
		// V1 contract, so get the VM and oracle address from the implementation contract
		disputeGame, err := f.faultDisputeGameForType(ctx, gameType)
		if err != nil {
			return nil, err
		}
		return disputeGame.Vm(ctx)
	}
	// V2 contract, so load the VM address from game args
	args, err := gameargs.Parse(gameArgs)
	if err != nil {
		return nil, fmt.Errorf("failed to parse game args for game type %v: %w", gameType, err)
	}
	return NewVMContract(args.Vm, f.multiCaller), nil
}

func (f *DisputeGameFactoryContract) GetGamePrestate(ctx context.Context, gameType gameTypes.GameType) (common.Hash, error) {
	defer f.metrics.StartContractRequest("GetGamePrestate")()
	gameArgs, err := f.getGameArgs(ctx, f.multiCaller, rpcblock.Latest, f.contract, gameType)
	if err != nil {
		return common.Hash{}, err
	}
	if len(gameArgs) == 0 {
		// V1 contract, so get the VM and oracle address from the implementation contract
		disputeGame, err := f.faultDisputeGameForType(ctx, gameType)
		if err != nil {
			return common.Hash{}, err
		}
		return disputeGame.GetAbsolutePrestateHash(ctx)
	}
	// V2 contract, so load the VM address from game args
	args, err := gameargs.Parse(gameArgs)
	if err != nil {
		return common.Hash{}, fmt.Errorf("failed to parse game args for game type %v: %w", gameType, err)
	}
	return args.AbsolutePrestate, nil
}

func (f *DisputeGameFactoryContract) faultDisputeGameForType(ctx context.Context, gameType gameTypes.GameType) (FaultDisputeGameContract, error) {
	addr, err := f.getGameImpl(ctx, gameType)
	if err != nil {
		return nil, err
	}
	return NewFaultDisputeGameContract(ctx, f.metrics, addr, f.multiCaller)
}

func (f *DisputeGameFactoryContract) GetGamesAtOrAfter(ctx context.Context, blockHash common.Hash, earliestTimestamp uint64) ([]gameTypes.GameMetadata, error) {
	defer f.metrics.StartContractRequest("GetGamesAtOrAfter")()
	if f.gameDiscoveryPageSize > 0 {
		return f.getGamesAtOrAfterByType(ctx, blockHash, earliestTimestamp)
	}
	count, err := f.GetGameCount(ctx, blockHash)
	if err != nil {
		return nil, err
	}
	batchSize := uint64(f.multiCaller.BatchSize())
	rangeEnd := count

	var games []gameTypes.GameMetadata
	for {
		if rangeEnd == uint64(0) {
			// rangeEnd is exclusive so if its 0 we've reached the end.
			return games, nil
		}
		rangeStart := uint64(0)
		if rangeEnd > batchSize {
			rangeStart = rangeEnd - batchSize
		}
		calls := make([]batching.Call, 0, rangeEnd-rangeStart)
		for i := rangeEnd - 1; ; i-- {
			calls = append(calls, f.contract.Call(methodGameAtIndex, new(big.Int).SetUint64(i)))
			// Break once we've added the last call to avoid underflow when rangeStart == 0
			if i == rangeStart {
				break
			}
		}

		results, err := f.multiCaller.Call(ctx, rpcblock.ByHash(blockHash), calls...)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch games: %w", err)
		}

		for i, result := range results {
			idx := rangeEnd - uint64(i) - 1
			game := f.decodeGame(idx, result)
			if game.Timestamp < earliestTimestamp {
				return games, nil
			}
			games = append(games, game)
		}
		rangeEnd = rangeStart
	}
}

func (f *DisputeGameFactoryContract) getGamesAtOrAfterByType(
	ctx context.Context,
	blockHash common.Hash,
	earliestTimestamp uint64,
) ([]gameTypes.GameMetadata, error) {
	count, err := f.GetGameCount(ctx, blockHash)
	if err != nil || count == 0 {
		return nil, err
	}

	seenTypes := make(map[gameTypes.GameType]struct{}, len(f.gameTypes))
	var games []gameTypes.GameMetadata
	for _, gameType := range f.gameTypes {
		if _, seen := seenTypes[gameType]; seen {
			continue
		}
		seenTypes[gameType] = struct{}{}

		start := count - 1
		previousTimestamp := ^uint64(0)
		for {
			result, err := f.multiCaller.SingleCall(
				ctx,
				rpcblock.ByHash(blockHash),
				f.contract.Call(methodFindLatestGames, gameType, new(big.Int).SetUint64(start), new(big.Int).SetUint64(f.gameDiscoveryPageSize)),
			)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch type %v games from index %d: %w", gameType, start, err)
			}

			var page []gameSearchResult
			result.GetStruct(0, &page)
			if uint64(len(page)) > f.gameDiscoveryPageSize {
				return nil, fmt.Errorf("findLatestGames returned %d results for page size %d", len(page), f.gameDiscoveryPageSize)
			}
			if len(page) == 0 {
				break
			}

			decodedPage := make([]gameTypes.GameMetadata, 0, len(page))
			previousIndex := start
			first := true
			for _, item := range page {
				game, err := decodeSearchResult(item, gameType)
				if err != nil {
					return nil, err
				}
				if game.Index > start || (!first && game.Index >= previousIndex) {
					return nil, fmt.Errorf("findLatestGames returned non-descending index %d after %d", game.Index, previousIndex)
				}
				if game.Timestamp > previousTimestamp {
					return nil, fmt.Errorf("findLatestGames returned non-descending timestamp %d after %d", game.Timestamp, previousTimestamp)
				}
				first = false
				previousIndex = game.Index
				previousTimestamp = game.Timestamp
				decodedPage = append(decodedPage, game)
			}

			stop := false
			for _, game := range decodedPage {
				if game.Timestamp < earliestTimestamp {
					stop = true
					break
				}
				games = append(games, game)
			}

			lastIndex := decodedPage[len(decodedPage)-1].Index
			if stop || lastIndex == 0 || uint64(len(page)) < f.gameDiscoveryPageSize {
				break
			}
			start = lastIndex - 1
		}
	}

	sort.Slice(games, func(i, j int) bool {
		return games[i].Index > games[j].Index
	})
	return games, nil
}

func decodeSearchResult(item gameSearchResult, expectedType gameTypes.GameType) (gameTypes.GameMetadata, error) {
	if item.Index == nil || !item.Index.IsUint64() {
		return gameTypes.GameMetadata{}, fmt.Errorf("findLatestGames returned invalid index: %v", item.Index)
	}
	gameType := binary.BigEndian.Uint32(item.Metadata[:4])
	timestamp := binary.BigEndian.Uint64(item.Metadata[4:12])
	if gameType != uint32(expectedType) {
		return gameTypes.GameMetadata{}, fmt.Errorf("findLatestGames returned game type %d while querying %d", gameType, expectedType)
	}
	if timestamp != item.Timestamp {
		return gameTypes.GameMetadata{}, fmt.Errorf("findLatestGames timestamp mismatch: metadata=%d result=%d", timestamp, item.Timestamp)
	}
	return gameTypes.GameMetadata{
		Index:     item.Index.Uint64(),
		GameType:  gameType,
		Timestamp: timestamp,
		Proxy:     common.BytesToAddress(item.Metadata[12:]),
	}, nil
}

func (f *DisputeGameFactoryContract) GetAllGames(ctx context.Context, blockHash common.Hash) ([]gameTypes.GameMetadata, error) {
	defer f.metrics.StartContractRequest("GetAllGames")()
	count, err := f.GetGameCount(ctx, blockHash)
	if err != nil {
		return nil, err
	}

	calls := make([]batching.Call, count)
	for i := uint64(0); i < count; i++ {
		calls[i] = f.contract.Call(methodGameAtIndex, new(big.Int).SetUint64(i))
	}

	results, err := f.multiCaller.Call(ctx, rpcblock.ByHash(blockHash), calls...)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch games: %w", err)
	}

	var games []gameTypes.GameMetadata
	for i, result := range results {
		games = append(games, f.decodeGame(uint64(i), result))
	}
	return games, nil
}

func (f *DisputeGameFactoryContract) CreateTx(ctx context.Context, gameType uint32, outputRoot common.Hash, l2BlockNum uint64, l2ChainID uint64) (txmgr.TxCandidate, error) {
	result, err := f.multiCaller.SingleCall(ctx, rpcblock.Latest, f.contract.Call(methodInitBonds, gameType))
	if err != nil {
		return txmgr.TxCandidate{}, fmt.Errorf("failed to fetch init bond: %w", err)
	}
	initBond := result.GetBigInt(0)
	rootClaim, extraData := createGameParams(gameType, outputRoot, l2BlockNum, l2ChainID)
	call := f.contract.Call(methodCreateGame, gameType, rootClaim, extraData)
	candidate, err := call.ToTxCandidate()
	if err != nil {
		return txmgr.TxCandidate{}, err
	}
	candidate.Value = initBond
	return candidate, err
}

func createGameParams(gameType uint32, outputRoot common.Hash, l2BlockNum uint64, l2ChainID uint64) (common.Hash, []byte) {
	switch gameTypes.GameType(gameType) {
	case gameTypes.SuperCannonKonaGameType, gameTypes.SuperPermissionedGameType:
		extraData := encodeSuperRootProof(l2BlockNum, l2ChainID, outputRoot)
		return crypto.Keccak256Hash(extraData), extraData
	default:
		return outputRoot, common.BigToHash(new(big.Int).SetUint64(l2BlockNum)).Bytes()
	}
}

func encodeSuperRootProof(timestamp uint64, l2ChainID uint64, outputRoot common.Hash) []byte {
	extraData := make([]byte, 1+8+32+32)
	extraData[0] = 0x01
	binary.BigEndian.PutUint64(extraData[1:9], timestamp)
	copy(extraData[9:41], common.BigToHash(new(big.Int).SetUint64(l2ChainID)).Bytes())
	copy(extraData[41:], outputRoot.Bytes())
	return extraData
}

func (f *DisputeGameFactoryContract) DecodeDisputeGameCreatedLog(rcpt *ethTypes.Receipt) (common.Address, uint32, common.Hash, error) {
	for _, log := range rcpt.Logs {
		if log.Address != f.contract.Addr() {
			// Not from this contract
			continue
		}
		name, result, err := f.contract.DecodeEvent(log)
		if err != nil {
			// Not a valid event
			continue
		}
		if name != eventDisputeGameCreated {
			// Not the event we're looking for
			continue
		}

		return result.GetAddress(0), result.GetUint32(1), result.GetHash(2), nil
	}
	return common.Address{}, 0, common.Hash{}, fmt.Errorf("%w: %v", ErrEventNotFound, eventDisputeGameCreated)
}

func (f *DisputeGameFactoryContract) decodeGame(idx uint64, result *batching.CallResult) gameTypes.GameMetadata {
	gameType := result.GetUint32(0)
	timestamp := result.GetUint64(1)
	proxy := result.GetAddress(2)
	return gameTypes.GameMetadata{
		Index:     idx,
		GameType:  gameType,
		Timestamp: timestamp,
		Proxy:     proxy,
	}
}
