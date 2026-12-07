#![cfg_attr(feature = "simd", feature(portable_simd))]
#![cfg_attr(
    feature = "tail-call",
    feature(explicit_tail_calls, rust_preserve_none_cc, macro_attr)
)]
#![cfg_attr(feature = "tail-call", allow(incomplete_features))]
#![allow(unused_crate_dependencies)]

#[cfg(all(
    feature = "fn-ptr-conversion-dispatch",
    feature = "switch-conversion-dispatch"
))]
compile_error!("`fn-ptr-conversion-dispatch` and `switch-conversion-dispatch` exclude each other");
#[cfg(all(feature = "switch-conversion-dispatch", feature = "tail-call"))]
compile_error!("`switch-conversion-dispatch` dispatches from a loop, so it excludes `tail-call`");

mod evmrs;
mod ffi;
mod interpreter;
mod types;
mod utils;

pub use evmc_vm;
use llvm_profile_wrappers::{
    llvm_profile_enabled, llvm_profile_reset_counters, llvm_profile_set_filename,
    llvm_profile_write_file,
};
#[cfg(feature = "mock")]
pub use types::MockExecutionContextTrait;
pub use types::{ExecutionContextTrait, MockExecutionMessage, Opcode, u256};

/// Dump coverage data when compiled with `RUSTFLAGS="-C instrument-coverage"`.
/// Otherwise this is a no-op.
#[unsafe(no_mangle)]
pub extern "C" fn evmrs_dump_coverage(filename: Option<&std::ffi::c_char>) {
    if llvm_profile_enabled() != 0 {
        llvm_profile_set_filename(filename);
        llvm_profile_write_file();
        llvm_profile_reset_counters();
    }
}

#[unsafe(no_mangle)]
pub extern "C" fn evmrs_is_coverage_enabled() -> u8 {
    llvm_profile_enabled()
}

#[cfg(feature = "mimalloc")]
use mimalloc::MiMalloc;

#[cfg(feature = "mimalloc")]
#[global_allocator]
static GLOBAL: MiMalloc = MiMalloc;
