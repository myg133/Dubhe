(module
  (import "env" "log" (func $log (param i32 i32)))
  (memory (export "memory") 1)
  (data (i32.const 0) "hello")
  (func (export "run") (param $in i32) (param $len i32) (param $out i32) (param $cap i32) (result i32)
    (call $log (i32.const 0) (i32.const 5))
    (i32.store8 (i32.const 20480) (i32.const 111))
    (i32.store8 (i32.const 20481) (i32.const 107))
    (i32.const 2)))
