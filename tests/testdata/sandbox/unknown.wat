(module
  (import "env" "exec" (func $exec (param i32) (result i32)))
  (memory (export "memory") 1)
  (func (export "run") (param $in i32) (param $len i32) (param $out i32) (param $cap i32) (result i32)
    (drop (call $exec (i32.const 0)))
    (i32.const 0)))
