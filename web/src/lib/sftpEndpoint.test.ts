import { describe, expect, it } from "vitest";
import { validSftpAddress, validSftpFingerprint } from "./sftpEndpoint";

// Same boundaries as TestSFTPClusterUnit_ValidSFTPAddress in the API.
const longest = ("a".repeat(63) + ".").repeat(3) + "b".repeat(61);
describe("remote SFTP endpoint input", () => {
  it.each([
    "files.example.com", "files.example.com:2222", "203.0.113.7:30222", "[2001:db8::1]:2222", "[2001:db8::1]",
    longest + ":1", "LOCALHOST:65535", "Bücher.example.:022", "example.", "[::1]:1",
    "123.example", "192.0.2.123:22", "192.0.2.123.", "255.255.255.255",
  ])("permits %s", address => expect(validSftpAddress(address)).toBe(true));

  it.each([
    "", " ", "a b", "http://x", "x/y", "user@x", "x?y", ":2222", "x:0", "x:65536", "x:port", "2001:db8::1", "[::1]:x",
    "files.example:", "files.example:+22", "files.\nexample", "files\rhost", "files\u00a0host", "host\0name",
    "[host]:22", "[host]", "[127.0.0.1]", "[::1]:", "[broken", "host]", longest + ":11", "-flag", "host-.test",
    "bad..domain", ".", "host..", "bad_name:2222", "host;other", "$(command)", "files|other:22", "files%20host",
    "a".repeat(64) + ".test", "files\u200bhost", "[fe80::1%eth0]", "[fe80::1%eth0]:22",
    "999.99.99.99", "1.2.3.256:22", "1.2.3", "127.0.0.01", "2130706433", "１９２.0.2.123",
  ])("rejects %j", address => expect(validSftpAddress(address)).toBe(false));

  it("requires 32 bytes with canonical unpadded OpenSSH SHA256 base64", () => {
    const prefix = "SHA256:" + "A".repeat(42);
    for (const c of "AEIMQUYcgkosw048") expect(validSftpFingerprint(prefix + c)).toBe(true);
    for (const c of ["", "C", "AA", "A=", "0=", "-", "_", "\n"]) expect(validSftpFingerprint(prefix + c)).toBe(false);
  });
});
