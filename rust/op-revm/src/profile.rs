//! Chain-selected precompile compatibility profiles.

use core::{fmt, str::FromStr};

/// Stable identity of the Dusk Stage 0 curve-precompile compatibility profile.
pub const DUSK_STAGE0_CURVES_V1: &str = "dusk-stage0-curves-v1";

/// A versioned, chain-selected Dusk precompile compatibility profile.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
#[cfg_attr(feature = "serde", derive(serde::Serialize, serde::Deserialize))]
pub enum DuskPrecompileProfile {
    /// Restricts variable-size curve precompiles to inputs routable through the complete
    /// Moonlight envelope.
    #[cfg_attr(feature = "serde", serde(rename = "dusk-stage0-curves-v1"))]
    Stage0CurvesV1,
}

impl DuskPrecompileProfile {
    /// Returns the stable configuration identity of this profile.
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::Stage0CurvesV1 => DUSK_STAGE0_CURVES_V1,
        }
    }
}

impl fmt::Display for DuskPrecompileProfile {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// Error returned for an unsupported Dusk precompile profile identity.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct ParseDuskPrecompileProfileError;

impl fmt::Display for ParseDuskPrecompileProfileError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("unsupported Dusk precompile profile")
    }
}

impl core::error::Error for ParseDuskPrecompileProfileError {}

impl FromStr for DuskPrecompileProfile {
    type Err = ParseDuskPrecompileProfileError;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        match value {
            DUSK_STAGE0_CURVES_V1 => Ok(Self::Stage0CurvesV1),
            _ => Err(ParseDuskPrecompileProfileError),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_only_the_stable_v1_identity() {
        assert_eq!(DUSK_STAGE0_CURVES_V1.parse(), Ok(DuskPrecompileProfile::Stage0CurvesV1));
        assert!("dusk-stage0-curves-v2".parse::<DuskPrecompileProfile>().is_err());
        assert!("".parse::<DuskPrecompileProfile>().is_err());
    }
}
