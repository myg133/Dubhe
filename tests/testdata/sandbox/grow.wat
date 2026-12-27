(module
  (memory (export "memory") 1)
  (func (export "run") (param $in i32) (param $len i32) (param $out i32) (param $cap i32) (result i32)
    (drop (memory.grow (i32.const 8)))
    (i32.store8 (i32.const 70000) (i32.const 1))
    (i32.const 0)))
