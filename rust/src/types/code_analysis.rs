#[cfg(any(
    feature = "switch-conversion-dispatch",
    feature = "fn-ptr-conversion-dispatch"
))]
use std::cmp::min;
use std::{ops::Deref, sync::Arc};

#[cfg(feature = "code-analysis-cache")]
use nohash_hasher::BuildNoHashHasher;

#[cfg(feature = "code-analysis-cache")]
use crate::types::Cache;
use crate::types::{CodeByteType, code_byte_type, u256};
#[cfg(any(
    feature = "switch-conversion-dispatch",
    feature = "fn-ptr-conversion-dispatch"
))]
use crate::types::{OpFnData, Opcode};

/// This type represents a hash value in form of a u256.
/// Because it is already a hash value there is no need to hash it again when implementing Hash.
#[cfg(feature = "code-analysis-cache")]
#[expect(non_camel_case_types)]
#[derive(Debug, PartialEq, Eq)]
struct u256Hash(u256);

#[cfg(feature = "code-analysis-cache")]
impl std::hash::Hash for u256Hash {
    fn hash<H: std::hash::Hasher>(&self, state: &mut H) {
        state.write_u64(self.0.into_u64_with_overflow().0);
    }
}

#[cfg(not(any(
    feature = "switch-conversion-dispatch",
    feature = "fn-ptr-conversion-dispatch"
)))]
pub type AnalysisItem<const STEPPABLE: bool> = CodeByteType;
#[cfg(any(
    feature = "switch-conversion-dispatch",
    feature = "fn-ptr-conversion-dispatch"
))]
pub type AnalysisItem<const STEPPABLE: bool> = OpFnData<STEPPABLE>;

pub struct CodeAnalysisCache<const STEPPABLE: bool>(
    #[cfg(feature = "code-analysis-cache")]
    Cache<u256Hash, CodeAnalysis<STEPPABLE>, BuildNoHashHasher<u64>>,
);

impl<const STEPPABLE: bool> Default for CodeAnalysisCache<STEPPABLE> {
    fn default() -> Self {
        Self::new(Self::DEFAULT_CACHE_SIZE)
    }
}

impl<const STEPPABLE: bool> CodeAnalysisCache<STEPPABLE> {
    #[cfg(not(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    )))]
    const DEFAULT_CACHE_SIZE: usize = 1 << 16; // value taken from evmzero
    // 48B for OpFnData instead of 1B for CodeByteType -> reduce size from 2^16 to about
    // 2^16 / 48 to keep roughly the same memory size
    // default to 2^13 nonetheless for better performance
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    const DEFAULT_CACHE_SIZE: usize = 1 << 13;

    #[allow(unused_variables)]
    pub fn new(size: usize) -> Self {
        std::cfg_select! {
            feature = "code-analysis-cache" => Self(Cache::new(size)),
            _ => Self(),
        }
    }

    #[cfg(test)]
    #[allow(clippy::unused_self)]
    pub fn capacity(&self) -> usize {
        std::cfg_select! {
            feature = "code-analysis-cache" => self.0.capacity(),
            _ => 0,
        }
    }
}

/// The analysis of a code, i.e. the entries that [`crate::types::Pc`] moves over.
#[derive(Clone, Debug)]
pub struct CodeAnalysis<const STEPPABLE: bool>(
    // Arc for shared ownership between a run and (if enabled) the code cache. It also
    // has the benefit of not allowing mutable access to the slice, so a pointer into the Arc is
    // valid for as long as the Arc lives.
    Arc<[AnalysisItem<STEPPABLE>]>,
);

impl<const STEPPABLE: bool> CodeAnalysis<STEPPABLE> {
    #[allow(unused_variables)]
    pub fn new(code: &[u8], code_hash: Option<u256>, cache: &CodeAnalysisCache<STEPPABLE>) -> Self {
        std::cfg_select! {
            feature = "code-analysis-cache" => match code_hash {
                Some(code_hash) if code_hash != u256::ZERO => cache
                    .0
                    .get_or_insert(u256Hash(code_hash), || Self::analyze_code(code)),
                _ => Self::analyze_code(code),
            },
            _ => Self::analyze_code(code),
        }
    }

    /// Converts an offset in the original code to the offset of the corresponding entry in the
    /// analysis.
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    pub fn analysis_offset(&self, code_offset: usize) -> usize {
        // Entry offsets (see [`OpFnData::get_code_offset`]) never decrease, so the entry to enter
        // at is the last one whose offset does not exceed code_offset. No entry sits at a higher
        // offset in the analysis than in the code, so there is nothing to find beyond code_offset.
        let end = min(code_offset, self.0.len() - 1);
        self.0[..=end]
            .partition_point(|item| item.get_code_offset() <= code_offset)
            .saturating_sub(1)
    }

    #[cfg(not(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    )))]
    fn analyze_code(code: &[u8]) -> Self {
        let mut code_byte_types = vec![CodeByteType::DataOrInvalid; code.len()];

        let mut pc = 0;
        while let Some(op) = code.get(pc).copied() {
            let (code_byte_type, data) = code_byte_type(op);
            code_byte_types[pc] = code_byte_type;
            pc += 1 + data;
        }

        Self(code_byte_types.into())
    }

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    fn analyze_code(code: &[u8]) -> Self {
        // Every code byte contributes at most one entry: opcodes and data bytes one each, push
        // data one padding entry per byte but only if a jump destination follows it. So
        // code.len() + 1 is an upper bound, not the exact count, and since an Arc cannot be shrunk
        // the unused tail is filled with terminators below.
        let mut analysis = Arc::new_uninit_slice(code.len() + 1); // +1 for terminator
        let entries = Arc::get_mut(&mut analysis).unwrap();
        let mut index = 0;

        let mut pc = 0;
        let mut no_ops = 0;
        // The data of the push right before the current instruction.
        let mut pushed = None;
        // The index and opcode of every JUMP and JUMPI right behind a push, with the pushed data.
        let mut jumps_behind_push = Vec::new();
        while let Some(op) = code.get(pc).copied() {
            let (code_byte_type, data_len) = code_byte_type(op);
            let pushed_before = pushed.take();

            pc += 1;
            match code_byte_type {
                CodeByteType::JumpDest => {
                    // for_each vectorizes the repeated entry, unlike a for loop.
                    OpFnData::skip_no_ops_iter(no_ops, pc - 1)
                        .enumerate()
                        .for_each(|(i, entry)| {
                            entries[index + i].write(entry);
                        });
                    index += no_ops;
                    no_ops = 0;
                    entries[index].write(OpFnData::jump_dest(pc - 1));
                    index += 1;
                }
                CodeByteType::Push => {
                    // Copying a fixed size window of the code to offset `32 - data_len` right
                    // aligns the push data in the first 32 bytes of the buffer. Unlike a copy of
                    // `data_len` bytes this does not compile to a call to memcpy.
                    let mut buf = [0; 64];
                    if let Some(window) = code.get(pc..pc + 32) {
                        buf[32 - data_len..64 - data_len].copy_from_slice(window);
                    } else {
                        let avail = code.len() - pc;
                        buf[32 - data_len..32 - data_len + avail].copy_from_slice(&code[pc..]);
                    }
                    let data = u256::from_be_bytes_words(*buf[..32].as_array().unwrap());
                    entries[index].write(OpFnData::func(op, data, pc - 1));
                    index += 1;
                    pushed = Some(data);

                    no_ops += data_len;
                    pc += data_len;
                }
                CodeByteType::Opcode => {
                    if let Some(dest) = pushed_before
                        && (op == Opcode::Jump as u8 || op == Opcode::JumpI as u8)
                    {
                        jumps_behind_push.push((index, op, dest));
                    }
                    entries[index].write(OpFnData::func(op, u256::ZERO, pc - 1));
                    index += 1;
                }
                CodeByteType::DataOrInvalid => {
                    entries[index].write(OpFnData::invalid(pc - 1));
                    index += 1;
                }
            };
        }

        // The walk writes at most one entry per code byte, so at least one of the code.len() + 1
        // entries is left over: the analysis always ends with the terminator and dispatching
        // needs no bounds check. Filling all remaining entries initializes the whole allocation.
        for entry in &mut entries[index..] {
            entry.write(OpFnData::terminator(pc));
        }

        // SAFETY: the loop above initialized every entry the walk did not write.
        let mut analysis = unsafe { analysis.assume_init() };

        // A jump behind a push of a jump destination becomes a static jump. Only now is it known
        // for every pushed value whether the entry it selects is a jump destination.
        let entries = Arc::get_mut(&mut analysis).unwrap();
        for (index, op, dest) in jumps_behind_push {
            let Ok(dest) = u64::try_from(dest) else {
                continue;
            };
            let dest = dest as usize;
            if entries
                .get(dest)
                .is_some_and(|entry| entry.code_byte_type() == CodeByteType::JumpDest)
            {
                let code_offset = entries[index].get_code_offset();
                entries[index] = OpFnData::static_jump(op, dest, code_offset);
            }
        }

        Self(analysis)
    }
}

impl<const STEPPABLE: bool> Deref for CodeAnalysis<STEPPABLE> {
    type Target = [AnalysisItem<STEPPABLE>];

    fn deref(&self) -> &Self::Target {
        &self.0
    }
}

#[cfg(test)]
mod tests {
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    use rstest::rstest;

    use super::*;
    use crate::types::Opcode;
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    use crate::types::{OpFnData, u256};

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    const DEST: u8 = Opcode::JumpDest as u8;
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    const JUMP: u8 = Opcode::Jump as u8;
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    const JUMPI: u8 = Opcode::JumpI as u8;
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    const PUSH1: u8 = Opcode::Push1 as u8;

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    const CODES: &[&[u8]] = {
        const ADD: u8 = Opcode::Add as u8;
        const DEST: u8 = Opcode::JumpDest as u8;
        const PUSH1: u8 = Opcode::Push1 as u8;
        const PUSH2: u8 = Opcode::Push2 as u8;
        const PUSH3: u8 = Opcode::Push3 as u8;
        &[
            &[],
            &[ADD],
            &[PUSH1, 0xff, ADD],
            &[PUSH2, 0xff], // push data runs past the end of the code
            &[0xc0, DEST],
            &[DEST, PUSH1, 0xff, DEST, ADD],
            &[PUSH3, 0xff, 0xff, DEST, DEST, PUSH1, DEST, DEST],
        ]
    };

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[test]
    fn analysis_offset_finds_the_last_entry_with_the_requested_code_offset() {
        for code in CODES {
            let analysis = CodeAnalysis::<false>::analyze_code(code);
            for (index, item) in analysis.iter().enumerate() {
                let offset = analysis.analysis_offset(item.get_code_offset());
                assert_eq!(analysis[offset].get_code_offset(), item.get_code_offset());
                assert!(offset >= index);
            }
        }

        let code = [
            Opcode::Add as u8,
            Opcode::Push1 as u8,
            0xff,
            Opcode::Add as u8,
        ];
        let analysis = CodeAnalysis::<false>::analyze_code(&code);
        assert_eq!(analysis.analysis_offset(2), 1);
    }

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[test]
    fn analysis_offset_clamps_a_code_offset_past_the_end_to_the_terminator() {
        for code in CODES {
            let analysis = CodeAnalysis::<false>::analyze_code(code);
            assert_eq!(
                analysis.analysis_offset(code.len() + 33),
                analysis.len() - 1
            );
        }
    }

    /// [`crate::types::Code::try_jump`] uses the code offset of a jump destination as its
    /// offset in the analysis.
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[test]
    fn jump_dest_entries_sit_at_their_code_offset() {
        for code in CODES {
            let analysis = CodeAnalysis::<false>::analyze_code(code);
            for (index, item) in analysis.iter().enumerate() {
                if item.code_byte_type() == CodeByteType::JumpDest {
                    assert_eq!(index, item.get_code_offset());
                }
            }
        }
    }

    #[cfg(not(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    )))]
    #[test]
    fn analyze_code_single_byte() {
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Add as u8]),
            [CodeByteType::Opcode]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Push2 as u8]),
            [CodeByteType::Opcode]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::JumpDest as u8]),
            [CodeByteType::JumpDest]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[0xc0]),
            [CodeByteType::DataOrInvalid]
        );
    }

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[test]
    fn analyze_code_single_byte() {
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Add as u8]),
            [
                OpFnData::<false>::func(Opcode::Add as u8, u256::ZERO, 0),
                OpFnData::terminator(1)
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Push2 as u8]),
            [
                OpFnData::<false>::func(Opcode::Push2 as u8, u256::ZERO, 0),
                OpFnData::terminator(3)
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::JumpDest as u8]),
            [OpFnData::jump_dest(0), OpFnData::terminator(1)]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[0xc0]),
            [OpFnData::invalid(0), OpFnData::terminator(1)]
        );
    }
    #[cfg(not(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    )))]
    #[test]
    fn analyze_code_jumpdest() {
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::JumpDest as u8, Opcode::Add as u8]),
            [CodeByteType::JumpDest, CodeByteType::Opcode]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::JumpDest as u8, 0xc0]),
            [CodeByteType::JumpDest, CodeByteType::DataOrInvalid]
        );
    }

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[test]
    fn analyze_code_jumpdest() {
        use crate::u256;

        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::JumpDest as u8, Opcode::Add as u8]),
            [
                OpFnData::jump_dest(0),
                OpFnData::<false>::func(Opcode::Add as u8, u256::ZERO, 1),
                OpFnData::terminator(2)
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::JumpDest as u8, 0xc0]),
            [
                OpFnData::jump_dest(0),
                OpFnData::invalid(1),
                OpFnData::terminator(2)
            ]
        );
    }

    #[cfg(not(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    )))]
    #[test]
    fn analyze_code_push_with_data() {
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push1 as u8,
                Opcode::Add as u8,
                Opcode::Add as u8
            ]),
            [
                CodeByteType::Opcode,
                CodeByteType::DataOrInvalid,
                CodeByteType::Opcode,
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Push1 as u8, Opcode::Add as u8, 0xc0]),
            [
                CodeByteType::Opcode,
                CodeByteType::DataOrInvalid,
                CodeByteType::DataOrInvalid,
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push1 as u8,
                Opcode::Add as u8,
                0xc0,
                Opcode::Add as u8
            ]),
            [
                CodeByteType::Opcode,
                CodeByteType::DataOrInvalid,
                CodeByteType::DataOrInvalid,
                CodeByteType::Opcode,
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push2 as u8,
                Opcode::Add as u8,
                Opcode::Add as u8,
                Opcode::Add as u8,
            ]),
            [
                CodeByteType::Opcode,
                CodeByteType::DataOrInvalid,
                CodeByteType::DataOrInvalid,
                CodeByteType::Opcode,
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push2 as u8,
                Opcode::Add as u8,
                Opcode::Add as u8,
                0xc0
            ]),
            [
                CodeByteType::Opcode,
                CodeByteType::DataOrInvalid,
                CodeByteType::DataOrInvalid,
                CodeByteType::DataOrInvalid,
            ]
        );
    }
    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[test]
    fn analyze_code_push_with_data() {
        use crate::u256;

        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push1 as u8,
                Opcode::Add as u8,
                Opcode::Add as u8
            ]),
            [
                OpFnData::<false>::func(Opcode::Push1 as u8, (Opcode::Add as u8).into(), 0),
                OpFnData::<false>::func(Opcode::Add as u8, u256::ZERO, 2),
                OpFnData::terminator(3),
                OpFnData::terminator(3),
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Push1 as u8, Opcode::Add as u8, 0xc0]),
            [
                OpFnData::<false>::func(Opcode::Push1 as u8, (Opcode::Add as u8).into(), 0),
                OpFnData::invalid(2),
                OpFnData::terminator(3),
                OpFnData::terminator(3),
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push1 as u8,
                Opcode::Add as u8,
                0xc0,
                Opcode::Add as u8
            ]),
            [
                OpFnData::<false>::func(Opcode::Push1 as u8, (Opcode::Add as u8).into(), 0),
                OpFnData::invalid(2),
                OpFnData::<false>::func(Opcode::Add as u8, u256::ZERO, 3),
                OpFnData::terminator(4),
                OpFnData::terminator(4),
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push2 as u8,
                Opcode::Add as u8,
                Opcode::Add as u8,
                Opcode::Add as u8,
            ]),
            [
                OpFnData::<false>::func(
                    Opcode::Push2 as u8,
                    (((Opcode::Add as u8 as u64) << 8) + Opcode::Add as u8 as u64).into(),
                    0
                ),
                OpFnData::<false>::func(Opcode::Add as u8, u256::ZERO, 3),
                OpFnData::terminator(4),
                OpFnData::terminator(4),
                OpFnData::terminator(4),
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[
                Opcode::Push2 as u8,
                Opcode::Add as u8,
                Opcode::Add as u8,
                0xc0
            ]),
            [
                OpFnData::<false>::func(
                    Opcode::Push2 as u8,
                    (((Opcode::Add as u8 as u64) << 8) + Opcode::Add as u8 as u64).into(),
                    0
                ),
                OpFnData::invalid(3),
                OpFnData::terminator(4),
                OpFnData::terminator(4),
                OpFnData::terminator(4),
            ]
        );
        let mut code = [0; 23];
        code[0] = Opcode::Push21 as u8;
        code[1] = 1;
        code[21] = 2;
        code[22] = Opcode::Add as u8;
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&code),
            [
                OpFnData::<false>::func(
                    Opcode::Push21 as u8,
                    (u256::ONE << u256::from(8 * 20u8)) + u256::from(2u8),
                    0
                ),
                OpFnData::<false>::func(Opcode::Add as u8, u256::ZERO, 22),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
                OpFnData::terminator(23),
            ]
        );

        // push data cut short by the end of the code is padded with zeros
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Push2 as u8, 0xff]),
            [
                OpFnData::<false>::func(Opcode::Push2 as u8, u256::from(0xff00u32), 0),
                OpFnData::terminator(3),
                OpFnData::terminator(3),
            ]
        );
        assert_eq!(
            *CodeAnalysis::<false>::analyze_code(&[Opcode::Push32 as u8]),
            [
                OpFnData::<false>::func(Opcode::Push32 as u8, u256::ZERO, 0),
                OpFnData::terminator(33),
            ]
        );
    }

    #[cfg(any(
        feature = "switch-conversion-dispatch",
        feature = "fn-ptr-conversion-dispatch"
    ))]
    #[rstest]
    #[case::jump_dest_ahead(&[PUSH1, 3, JUMP, DEST], 1, Some(3))]
    #[case::jump_dest_behind(&[DEST, PUSH1, 0, JUMP], 2, Some(0))]
    #[case::jump_i(&[PUSH1, 3, JUMPI, DEST], 1, Some(3))]
    #[case::opcode(&[PUSH1, 2, JUMP, DEST], 1, None)]
    #[case::push_data_that_looks_like_a_jump_dest(&[PUSH1, 4, JUMP, PUSH1, DEST], 1, None)]
    #[case::past_the_end(&[PUSH1, 9, JUMP, DEST], 1, None)]
    #[case::jump_dest_in_the_low_64_bits(
        &[Opcode::Push9 as u8, 1, 0, 0, 0, 0, 0, 0, 0, 11, JUMP, DEST],
        1,
        None
    )]
    #[case::not_right_behind_the_push(&[PUSH1, 4, Opcode::Dup1 as u8, JUMP, DEST], 2, None)]
    fn analyze_code_turns_jumps_right_behind_a_push_of_a_jump_dest_into_static_jumps(
        #[case] code: &[u8],
        #[case] index: usize,
        #[case] dest: Option<usize>,
    ) {
        let analysis = CodeAnalysis::<false>::analyze_code(code);
        let code_offset = analysis[index].get_code_offset();
        let op = code[code_offset];
        let expected = match dest {
            Some(dest) => OpFnData::static_jump(op, dest, code_offset),
            None => OpFnData::func(op, u256::ZERO, code_offset),
        };
        assert_eq!(analysis[index], expected);
    }
}
