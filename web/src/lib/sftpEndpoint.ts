/** Validate new endpoint writes. Older stored values remain visible. */
export function validSftpFingerprint(value: string): boolean {
  // OpenSSH SHA256 has 32 bytes, so the last two bits of the final
  // unpadded base64 character must be zero.
  return /^SHA256:[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]$/.test(value);
}

export function validSftpAddress(address: string): boolean {
  if (!address || new TextEncoder().encode(address).length > 255 || /[\s\p{Cc}\p{Cf}/\\@?#%]/u.test(address)) return false;
  const match = /^(?:\[([0-9A-Fa-f:.]+)\]|([^:[\]]+))(?::([0-9]+))?$/.exec(address);
  if (!match) return false;
  const [, ipv6, host, port] = match;
  if (port && (Number(port) < 1 || Number(port) > 65535)) return false;
  try {
    if (ipv6) return new URL("https://[" + ipv6 + "]").hostname.startsWith("[");
    // A suffix lets the URL parser apply IDNA without converting a numeric
    // hostname to a shortened or octal IPv4 address.
    const suffix = ".invalid";
    const ascii = new URL("https://" + host + suffix).hostname;
    if (!ascii.endsWith(suffix)) return false;
    const name = ascii.slice(0, -suffix.length).replace(/\.$/, "");
    const labels = name.split(".");
    if (name.length > 253 || labels.some(label => !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) return false;
    if (/^[0-9.]+$/.test(name)) {
      return name === host.replace(/\.$/, "") && labels.length === 4 &&
        labels.every(label => Number(label) <= 255 && String(Number(label)) === label);
    }
    return true;
  } catch {
    return false;
  }
}
