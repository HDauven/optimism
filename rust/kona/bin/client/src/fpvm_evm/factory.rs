//! [`EvmFactory`] implementation for the EVM in the FPVM environment.

use super::{precompiles::OpFpvmPrecompiles, tx::FpvmOpTx};
use alloc::collections::BTreeMap;
use alloy_evm::{Database, EvmEnv, EvmFactory};
use alloy_op_evm::{
    OpEvm, OpEvmContext, OpTx, OpTxError,
    post_exec::{PostExecEvmFactoryHooks, PostExecExecutedTx, PostExecTxContext, WarmingState},
};
use kona_genesis::DuskPrecompileProfile;
use kona_preimage::{HintWriterClient, PreimageOracleClient};
use op_revm::{L1BlockInfo, OpBuilder, OpHaltReason, OpSpecId, OpTransaction};
use revm::{
    Context, Inspector, MainContext,
    context::{BlockEnv, CfgEnv, DBErrorMarker, result::EVMError},
    inspector::NoOpInspector,
};

/// Factory producing [`OpEvm`]s with FPVM-accelerated precompile overrides enabled.
#[derive(Debug, Clone)]
pub struct FpvmOpEvmFactory<H, O> {
    /// The hint writer.
    hint_writer: H,
    /// The oracle reader.
    oracle_reader: O,
    /// Enabled profiles keyed by immutable L2 chain ID configuration.
    precompile_profiles: BTreeMap<u64, DuskPrecompileProfile>,
}

impl<H, O> FpvmOpEvmFactory<H, O>
where
    H: HintWriterClient + Clone + Send + Sync,
    O: PreimageOracleClient + Clone + Send + Sync,
{
    /// Creates a new [`FpvmOpEvmFactory`].
    pub fn new(hint_writer: H, oracle_reader: O) -> Self {
        Self { hint_writer, oracle_reader, precompile_profiles: BTreeMap::new() }
    }

    /// Adds a profile selected by one immutable rollup configuration.
    pub fn with_precompile_profile(
        mut self,
        chain_id: u64,
        profile: Option<DuskPrecompileProfile>,
    ) -> Self {
        if let Some(profile) = profile {
            self.precompile_profiles.insert(chain_id, profile);
        }
        self
    }

    /// Adds profiles selected by a set of immutable rollup configurations.
    pub fn with_precompile_profiles(
        mut self,
        profiles: impl IntoIterator<Item = (u64, Option<DuskPrecompileProfile>)>,
    ) -> Self {
        for (chain_id, profile) in profiles {
            if let Some(profile) = profile {
                self.precompile_profiles.insert(chain_id, profile);
            }
        }
        self
    }

    /// Returns the typed profile configured for an L2 chain, if any.
    pub fn precompile_profile(&self, chain_id: u64) -> Option<DuskPrecompileProfile> {
        self.precompile_profiles.get(&chain_id).copied()
    }

    /// Returns a reference to the inner [`HintWriterClient`].
    pub fn hint_writer(&self) -> &H {
        &self.hint_writer
    }

    /// Returns a reference to the inner [`PreimageOracleClient`].
    pub fn oracle_reader(&self) -> &O {
        &self.oracle_reader
    }
}

impl<H, O> PostExecEvmFactoryHooks for FpvmOpEvmFactory<H, O>
where
    H: HintWriterClient + Clone + Send + Sync + 'static,
    O: PreimageOracleClient + Clone + Send + Sync + 'static,
{
    fn begin_post_exec_tx<DB, I>(evm: &mut Self::Evm<DB, I>, ctx: PostExecTxContext)
    where
        DB: Database,
        I: Inspector<Self::Context<DB>>,
    {
        evm.begin_post_exec_tx(ctx);
    }

    fn take_last_post_exec_tx_result<DB, I>(evm: &mut Self::Evm<DB, I>) -> PostExecExecutedTx
    where
        DB: Database,
        I: Inspector<Self::Context<DB>>,
    {
        evm.take_last_post_exec_tx_result()
    }

    fn warming_state<DB, I>(evm: &Self::Evm<DB, I>) -> WarmingState
    where
        DB: Database,
        I: Inspector<Self::Context<DB>>,
    {
        evm.warming_state()
    }

    fn seed_warming_state<DB, I>(evm: &mut Self::Evm<DB, I>, state: WarmingState)
    where
        DB: Database,
        I: Inspector<Self::Context<DB>>,
    {
        evm.seed_warming_state(state);
    }
}

impl<H, O> EvmFactory for FpvmOpEvmFactory<H, O>
where
    H: HintWriterClient + Clone + Send + Sync + 'static,
    O: PreimageOracleClient + Clone + Send + Sync + 'static,
{
    type Evm<DB: Database, I: Inspector<OpEvmContext<DB>>> =
        OpEvm<DB, I, OpFpvmPrecompiles<H, O>, FpvmOpTx>;
    type Context<DB: Database> = OpEvmContext<DB>;
    type Tx = FpvmOpTx;
    type Error<DBError: DBErrorMarker> = EVMError<DBError, OpTxError>;
    type HaltReason = OpHaltReason;
    type Spec = OpSpecId;
    type Precompiles = OpFpvmPrecompiles<H, O>;
    type BlockEnv = BlockEnv;

    fn create_evm<DB: Database>(
        &self,
        db: DB,
        input: EvmEnv<OpSpecId>,
    ) -> Self::Evm<DB, NoOpInspector> {
        let spec_id = *input.spec_id();
        let profile = self.precompile_profile(input.cfg_env.chain_id);
        let revm_evm = Context::mainnet()
            .with_tx(OpTx(OpTransaction::builder().build_fill()))
            .with_cfg(CfgEnv::new_with_spec(OpSpecId::BEDROCK))
            .with_chain(L1BlockInfo::default())
            .with_db(db)
            .with_block(input.block_env)
            .with_cfg(input.cfg_env)
            .build_op_with_inspector(NoOpInspector {})
            .with_precompiles(OpFpvmPrecompiles::new_with_spec_and_profile(
                spec_id,
                self.hint_writer.clone(),
                self.oracle_reader.clone(),
                profile,
            ));

        OpEvm::new(revm_evm, false)
    }

    fn create_evm_with_inspector<DB: Database, I: Inspector<Self::Context<DB>>>(
        &self,
        db: DB,
        input: EvmEnv<OpSpecId>,
        inspector: I,
    ) -> Self::Evm<DB, I> {
        let spec_id = *input.spec_id();
        let profile = self.precompile_profile(input.cfg_env.chain_id);
        let revm_evm = Context::mainnet()
            .with_tx(OpTx(OpTransaction::builder().build_fill()))
            .with_cfg(CfgEnv::new_with_spec(OpSpecId::BEDROCK))
            .with_chain(L1BlockInfo::default())
            .with_db(db)
            .with_block(input.block_env)
            .with_cfg(input.cfg_env)
            .build_op_with_inspector(inspector)
            .with_precompiles(OpFpvmPrecompiles::new_with_spec_and_profile(
                spec_id,
                self.hint_writer.clone(),
                self.oracle_reader.clone(),
                profile,
            ));

        OpEvm::new(revm_evm, true)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use alloy_primitives::{Address, Bytes, U256};
    use async_trait::async_trait;
    use kona_preimage::{
        HintWriterClient, PreimageKey, PreimageOracleClient, errors::PreimageOracleResult,
    };
    use kona_proof::{Hint, HintType};
    use revm::{
        database::EmptyDB,
        handler::PrecompileProvider,
        interpreter::{CallInput, CallInputs, CallScheme, CallValue, InstructionResult},
        precompile::{bls12_381_const, bn254},
    };
    use std::sync::{Arc, Mutex};

    const GAS_LIMIT: u64 = 100_000_000;
    const TEST_CHAIN_ID: u64 = 0;

    /// Deterministic host fixture for all-zero valid inputs. The production accelerated functions
    /// still perform their real validation, gas calculation, hint, and oracle boundary calls.
    #[derive(Clone, Debug, Default)]
    struct ZeroInputOracle {
        last_hint: Arc<Mutex<Option<Vec<u8>>>>,
    }

    #[async_trait]
    impl HintWriterClient for ZeroInputOracle {
        async fn write(&self, hint: &str) -> PreimageOracleResult<()> {
            let parsed: Hint<HintType> = hint.parse().expect("valid precompile hint");
            assert!(matches!(parsed.ty, HintType::L1Precompile));
            self.last_hint.lock().unwrap().replace(parsed.data.as_ref().to_vec());
            Ok(())
        }
    }

    #[async_trait]
    impl PreimageOracleClient for ZeroInputOracle {
        async fn get(&self, _key: PreimageKey) -> PreimageOracleResult<Vec<u8>> {
            let hint = self.last_hint.lock().unwrap().clone().expect("hint before oracle read");
            let address = Address::from_slice(&hint[..20]);
            let output_len = if address == bls12_381_const::G1_MSM_ADDRESS {
                128
            } else if address == bls12_381_const::G2_MSM_ADDRESS {
                256
            } else {
                32
            };
            let mut response = vec![0; output_len + 1];
            response[0] = 1;
            if address == bn254::pair::ADDRESS || address == bls12_381_const::PAIRING_ADDRESS {
                response[output_len] = 1;
            }
            Ok(response)
        }

        async fn get_exact(&self, key: PreimageKey, buf: &mut [u8]) -> PreimageOracleResult<()> {
            let response = self.get(key).await?;
            buf.copy_from_slice(&response);
            Ok(())
        }
    }

    fn call_inputs(address: Address, input_len: usize) -> CallInputs {
        CallInputs {
            input: CallInput::Bytes(vec![0; input_len].into()),
            return_memory_offset: 0..0,
            gas_limit: GAS_LIMIT,
            reservoir: 0,
            bytecode_address: address,
            known_bytecode: (revm::primitives::KECCAK_EMPTY, revm::bytecode::Bytecode::new()),
            target_address: Address::ZERO,
            caller: Address::ZERO,
            value: CallValue::Transfer(U256::ZERO),
            scheme: CallScheme::Call,
            is_static: false,
            charged_new_account_state_gas: false,
        }
    }

    fn evm_env() -> EvmEnv<OpSpecId> {
        let mut cfg = CfgEnv::new_with_spec(OpSpecId::JOVIAN);
        cfg.chain_id = TEST_CHAIN_ID;
        EvmEnv::new(cfg, BlockEnv::default())
    }

    #[test]
    fn dusk_profile_parity_export_from_factory_provider() {
        let client = ZeroInputOracle::default();
        let profiled_factory = FpvmOpEvmFactory::new(client.clone(), client.clone())
            .with_precompile_profile(TEST_CHAIN_ID, Some(DuskPrecompileProfile::Stage0CurvesV1));
        let upstream_factory = FpvmOpEvmFactory::new(client.clone(), client);
        assert_eq!(
            profiled_factory.precompile_profile(TEST_CHAIN_ID),
            Some(DuskPrecompileProfile::Stage0CurvesV1),
            "the factory must install the selected profile",
        );
        assert_eq!(upstream_factory.precompile_profile(TEST_CHAIN_ID), None);

        let mut profiled = profiled_factory.create_evm(EmptyDB::default(), evm_env()).into_inner();
        let mut upstream = upstream_factory.create_evm(EmptyDB::default(), evm_env()).into_inner();
        let operations = [
            ("bn254_pairing", bn254::pair::ADDRESS, 192, 31_296),
            ("bls12_381_g1_msm", bls12_381_const::G1_MSM_ADDRESS, 160, 31_200),
            ("bls12_381_g2_msm", bls12_381_const::G2_MSM_ADDRESS, 288, 31_104),
            ("bls12_381_pairing", bls12_381_const::PAIRING_ADDRESS, 384, 31_104),
        ];

        macro_rules! emit {
                ($evm:expr, $operation:expr, $case:expr, $profile:expr, $address:expr, $input_len:expr) => {{
                    let (provider, context) = (&mut $evm.0.precompiles, &mut $evm.0.ctx);
                    let result = provider
                        .run(context, &call_inputs($address, $input_len))
                        .unwrap()
                        .expect("parity precompile must be factory-installed");
                    let (status, gas_used, output) = match result.result {
                        InstructionResult::Return => (
                            "success",
                            GAS_LIMIT - result.gas.remaining(),
                            result.output,
                        ),
                        InstructionResult::PrecompileError => {
                            ("precompile_error", 0, Bytes::new())
                        }
                        InstructionResult::PrecompileOOG => ("out_of_gas", 0, Bytes::new()),
                        other => panic!("unexpected parity result: {other:?}"),
                    };
                    println!(
                        "DUSK_PARITY {{\"operation\":\"{}\",\"case\":\"{}\",\"profile\":\"{}\",\"input_len\":{},\"status\":\"{status}\",\"output\":\"0x{}\",\"gas_used\":{gas_used}}}",
                        $operation,
                        $case,
                        $profile,
                        $input_len,
                        alloy_primitives::hex::encode(output),
                    );
                }};
            }

        for (operation, address, width, ceiling) in operations {
            emit!(profiled, operation, "below", "enabled", address, ceiling - width);
            emit!(profiled, operation, "ceiling", "enabled", address, ceiling);
            emit!(profiled, operation, "above", "enabled", address, ceiling + width);
            emit!(profiled, operation, "malformed", "enabled", address, 1);
            emit!(upstream, operation, "above", "disabled", address, ceiling + width);
        }
    }
}
