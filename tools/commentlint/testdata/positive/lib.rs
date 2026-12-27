fn main() {
    let url = "https://example.com//path";
    let raw = r#"/* not a comment */ // nor this"#;
    let ch = '/';
    let byte = b"# not a comment";
    println!("{} {} {} {:?}", url, raw, ch, byte);
}
