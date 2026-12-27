(module
  (memory (export "memory") 1)
  (func (export "run") (param $in i32) (param $len i32) (param $out i32) (param $cap i32) (result i32)
    (drop (i32.load (i32.const 999999)))
    (i32.const 0)))
