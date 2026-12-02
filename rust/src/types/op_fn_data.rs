#[cfg(feature = "fn-ptr-conversion-dispatch")]
use crate::interpreter::{self, OpFn};
use crate::{Opcode, types::CodeByteType, u256};

/// An entry of a [`crate::types::CodeAnalysis`]: the opcode (`switch-conversion-dispatch`) or the
/// handler (`fn-ptr-conversion-dispatch`) to dispatch to, the data it reads and the code offset it
/// reports.
// With `fn-ptr-conversion-dispatch`, all function pointers stored here are pointers to functions
// implementing opcodes and come from the same jumptable. This means that for the same opcode we
// always get the same function pointer. Since the pointers are the top entry point of the function
// implementing the opcode, two different opcodes cannot have the same function pointer because then
// they would do the same thing. This means that comparing function pointers for equality is
// equivalent to comparing the opcodes they implement for equality.
#[derive(Clone, Debug)]
#[cfg_attr(
    test,
    derive(PartialEq),
    allow(unpredictable_function_pointer_comparisons)
)]
pub struct OpFnData<const STEPPABLE: bool> {
    /// The handler of the opcode.
    #[cfg(feature = "fn-ptr-conversion-dispatch")]
    func: OpFn<STEPPABLE>,
    /// The opcode, which the loop matches on.
    #[cfg(feature = "switch-conversion-dispatch")]
    op: u8,
    /// The push data, for a skip-no-ops entry the distance to the jump destination, or for a
    /// static jump its jump destination.
    data: u256,
    /// The code offset of the instruction, or for padding that of the jump destination behind it.
    code_offset: u64,
}

const _: () = assert!(size_of::<OpFnData<false>>() == 48);

impl<const STEPPABLE: bool> OpFnData<STEPPABLE> {
    /// Creates a new [`OpFnData`] with the handler of `op`, or with `switch-conversion-dispatch`
    /// with `op`.
    pub fn func(op: u8, data: u256, code_offset: usize) -> Self {
        Self {
            #[cfg(feature = "fn-ptr-conversion-dispatch")]
            func: interpreter::get_jumptable()[op as usize],
            #[cfg(feature = "switch-conversion-dispatch")]
            op,
            data,
            code_offset: code_offset as u64,
        }
    }

    /// Creates a new [`OpFnData`] for an invalid opcode. It holds the [`Opcode::Invalid`] handler
    /// so that executing it fails without a separate check during dispatch.
    pub fn invalid(code_offset: usize) -> Self {
        Self::func(Opcode::Invalid as u8, u256::ZERO, code_offset)
    }

    /// Returns the `count` padding entries in front of a jump destination: a skip-no-ops entry
    /// followed by no-ops, or nothing if `count` is zero. They all report the code offset of that
    /// jump destination, which is the only offset reachable through them.
    pub fn skip_no_ops_iter(count: usize, code_offset: usize) -> impl Iterator<Item = Self> {
        let skip_no_ops = Self::func(Opcode::SkipNoOps as u8, (count as u64).into(), code_offset);
        let no_op = Self::func(Opcode::NoOp as u8, u256::ZERO, code_offset);
        std::iter::once(skip_no_ops)
            .take(count.min(1))
            .chain(std::iter::repeat_n(no_op, count.saturating_sub(1)))
    }

    /// Creates a new [`OpFnData`] for a static jump: a JUMP or JUMPI directly behind a PUSH of
    /// the jump destination `dest`. Its handler takes the destination from the entry if it pops
    /// `dest`, see [`crate::types::Code::try_jump`]. `op` is the opcode of the jump.
    pub fn static_jump(op: u8, dest: usize, code_offset: usize) -> Self {
        let op = if op == Opcode::Jump as u8 {
            Opcode::StaticJump
        } else {
            Opcode::StaticJumpI
        };
        Self::func(op as u8, dest.into(), code_offset)
    }

    /// Creates a new [`OpFnData`] for a jump destination.
    pub fn jump_dest(code_offset: usize) -> Self {
        Self::func(Opcode::JumpDest as u8, u256::ZERO, code_offset)
    }

    /// Creates a new [`OpFnData`] for the terminator appended to every code analysis. Running past
    /// the end of the code stops execution, so dispatching needs no bounds check as long as the
    /// program counter cannot jump past this entry. Its code offset is the pc reached after the
    /// last instruction, which is the code length or, if the data of a trailing push is truncated,
    /// past it.
    pub fn terminator(code_offset: usize) -> Self {
        Self::func(Opcode::Stop as u8, u256::ZERO, code_offset)
    }

    /// Returns the [`CodeByteType`] of the entry, derived from its handler or opcode. Push opcodes
    /// report [`CodeByteType::Opcode`].
    pub fn code_byte_type(&self) -> CodeByteType {
        let holds = |op: Opcode| {
            std::cfg_select! {
                feature = "switch-conversion-dispatch" => self.op == op as u8,
                _ => std::ptr::fn_addr_eq(
                    self.func,
                    interpreter::get_jumptable::<STEPPABLE>()[op as u8 as usize],
                ),
            }
        };
        if holds(Opcode::JumpDest) {
            CodeByteType::JumpDest
        } else if holds(Opcode::Invalid) {
            CodeByteType::DataOrInvalid
        } else {
            CodeByteType::Opcode
        }
    }

    /// Returns the handler.
    #[cfg(feature = "fn-ptr-conversion-dispatch")]
    pub fn get_func(&self) -> OpFn<STEPPABLE> {
        self.func
    }

    /// Returns the opcode.
    #[cfg(feature = "switch-conversion-dispatch")]
    pub fn get_op(&self) -> u8 {
        self.op
    }

    /// Returns the data.
    pub fn get_data(&self) -> u256 {
        self.data
    }

    /// Returns the code offset.
    pub fn get_code_offset(&self) -> usize {
        self.code_offset as usize
    }
}

#[cfg(test)]
mod tests {
    use rstest::rstest;

    use super::*;

    const ADD: u8 = Opcode::Add as u8;

    #[test]
    fn op_fn_data_func_sets_the_handler_or_opcode_the_data_and_the_code_offset() {
        let entry = OpFnData::<false>::func(ADD, 1u8.into(), 2);
        #[cfg(feature = "switch-conversion-dispatch")]
        assert_eq!(entry.get_op(), ADD);
        #[cfg(feature = "fn-ptr-conversion-dispatch")]
        assert!(std::ptr::fn_addr_eq(
            entry.get_func(),
            interpreter::get_jumptable::<false>()[ADD as usize]
        ));
        assert_eq!(entry.get_data(), 1u8.into());
        assert_eq!(entry.get_code_offset(), 2);
    }

    #[test]
    fn op_fn_data_invalid_holds_invalid_zero_data_and_the_code_offset() {
        assert_eq!(
            OpFnData::<false>::invalid(2),
            OpFnData::func(Opcode::Invalid as u8, u256::ZERO, 2)
        );
    }

    #[rstest]
    #[case::zero(0, 4, vec![])]
    #[case::one(1, 5, vec![OpFnData::func(Opcode::SkipNoOps as u8, 1u8.into(), 5)])]
    #[case::three(
        3,
        7,
        vec![
            OpFnData::func(Opcode::SkipNoOps as u8, 3u8.into(), 7),
            OpFnData::func(Opcode::NoOp as u8, u256::ZERO, 7),
            OpFnData::func(Opcode::NoOp as u8, u256::ZERO, 7),
        ]
    )]
    fn op_fn_data_skip_no_ops_iter_returns_count_padding_entries_all_with_the_code_offset_of_the_jump_dest(
        #[case] count: usize,
        #[case] code_offset: usize,
        #[case] expected: Vec<OpFnData<false>>,
    ) {
        assert_eq!(
            OpFnData::skip_no_ops_iter(count, code_offset).collect::<Vec<_>>(),
            expected
        );
    }

    #[rstest]
    #[case::jump(Opcode::Jump, Opcode::StaticJump)]
    #[case::jump_i(Opcode::JumpI, Opcode::StaticJumpI)]
    fn op_fn_data_static_jump_holds_the_static_handler_the_destination_and_the_code_offset(
        #[case] op: Opcode,
        #[case] static_op: Opcode,
    ) {
        assert_eq!(
            OpFnData::<false>::static_jump(op as u8, 3, 2),
            OpFnData::func(static_op as u8, 3u8.into(), 2)
        );
    }

    #[test]
    fn op_fn_data_jump_dest_holds_jump_dest_zero_data_and_the_code_offset() {
        assert_eq!(
            OpFnData::<false>::jump_dest(2),
            OpFnData::func(Opcode::JumpDest as u8, u256::ZERO, 2)
        );
    }

    #[test]
    fn op_fn_data_terminator_holds_stop_zero_data_and_the_code_offset() {
        assert_eq!(
            OpFnData::<false>::terminator(2),
            OpFnData::func(Opcode::Stop as u8, u256::ZERO, 2)
        );
    }

    #[rstest]
    #[case::jump_dest(OpFnData::jump_dest(0), CodeByteType::JumpDest)]
    #[case::invalid(OpFnData::invalid(0), CodeByteType::DataOrInvalid)]
    #[case::opcode(OpFnData::func(ADD, u256::ZERO, 0), CodeByteType::Opcode)]
    #[case::push(OpFnData::func(Opcode::Push1 as u8, u256::ONE, 0), CodeByteType::Opcode)]
    #[case::skip_no_ops(
        OpFnData::func(Opcode::SkipNoOps as u8, u256::ONE, 0),
        CodeByteType::Opcode
    )]
    #[case::no_op(OpFnData::func(Opcode::NoOp as u8, u256::ZERO, 0), CodeByteType::Opcode)]
    #[case::terminator(OpFnData::terminator(0), CodeByteType::Opcode)]
    fn op_fn_data_code_byte_type_derives_the_type_from_the_handler_or_opcode(
        #[case] entry: OpFnData<false>,
        #[case] expected: CodeByteType,
    ) {
        assert_eq!(entry.code_byte_type(), expected);
    }

    #[cfg(feature = "fn-ptr-conversion-dispatch")]
    #[test]
    fn op_fn_data_get_func_returns_the_handler() {
        let func = interpreter::get_jumptable::<false>()[ADD as usize];
        let entry = OpFnData {
            func,
            data: u256::ZERO,
            code_offset: 0,
        };
        assert!(std::ptr::fn_addr_eq(entry.get_func(), func));
    }

    #[cfg(feature = "switch-conversion-dispatch")]
    #[test]
    fn op_fn_data_get_op_returns_the_opcode() {
        let entry = OpFnData::<false> {
            op: ADD,
            data: u256::ZERO,
            code_offset: 0,
        };
        assert_eq!(entry.get_op(), ADD);
    }

    #[test]
    fn op_fn_data_get_data_returns_the_data() {
        assert_eq!(
            OpFnData::<false>::func(ADD, 1u8.into(), 0).get_data(),
            1u8.into()
        );
    }

    #[test]
    fn op_fn_data_get_code_offset_returns_the_code_offset() {
        assert_eq!(
            OpFnData::<false>::func(ADD, u256::ZERO, 2).get_code_offset(),
            2
        );
    }

    #[cfg(feature = "fn-ptr-conversion-dispatch")]
    #[test]
    fn op_fn_data_debug_prints_the_handler_address_the_data_and_the_code_offset() {
        let func = interpreter::get_jumptable::<false>()[ADD as usize];
        assert_eq!(
            format!("{:?}", OpFnData::<false>::func(ADD, u256::ONE, 2)),
            format!(
                "OpFnData {{ func: {:?}, data: u256(1), code_offset: 2 }}",
                func as *const u8
            )
        );
    }

    #[cfg(feature = "switch-conversion-dispatch")]
    #[test]
    fn op_fn_data_debug_prints_the_opcode_the_data_and_the_code_offset() {
        assert_eq!(
            format!("{:?}", OpFnData::<false>::func(ADD, u256::ONE, 2)),
            "OpFnData { op: 1, data: u256(1), code_offset: 2 }"
        );
    }
}
