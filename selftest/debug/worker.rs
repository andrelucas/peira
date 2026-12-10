#[no_mangle]
#[inline(never)]
extern "C" fn rust_checkpoint(value: i32) -> i32 {
    value + 1
}

#[test]
fn rust_worker() {
    let passed = rust_checkpoint(41) == 42;
    let failure = if passed { "" } else { "<failure/>" };
    std::fs::write(
        std::env::var("PEIRA_REPORT_PATH").expect("report path"),
        format!("<testsuite><testcase name=\"rust checkpoint\">{failure}</testcase></testsuite>"),
    )
    .expect("write test report");
    assert!(passed);
}
