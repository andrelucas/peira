#include <cstdlib>
#include <fstream>

__attribute__((noinline)) int cpp_checkpoint(int value) {
    return value + 1;
}

int main() {
    const auto *path = std::getenv("PEIRA_REPORT_PATH");
    if (!path) {
        return 2;
    }
    const bool passed = cpp_checkpoint(41) == 42;
    std::ofstream report(path);
    report << "<testsuite><testcase name=\"cpp checkpoint\">"
           << (passed ? "" : "<failure/>") << "</testcase></testsuite>";
    return report && passed ? 0 : 1;
}
