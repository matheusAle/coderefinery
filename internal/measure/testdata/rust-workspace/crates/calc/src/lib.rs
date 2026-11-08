//! A calculator whose type lives in a private module, re-exported here.
mod ops;

pub use crate::ops::Calc;
