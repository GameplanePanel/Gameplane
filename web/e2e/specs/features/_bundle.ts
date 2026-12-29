import { gzipSync } from "node:zlib";

// A minimal ustar writer: the upload endpoint takes a .tar.gz and the web
// package has no tar library.
export function tarGz(files: Record<string, string>): Buffer {
  const blocks: Buffer[] = [];
  for (const [path, content] of Object.entries(files)) {
    const body = Buffer.from(content, "utf8");
    const header = Buffer.alloc(512);
    const octal = (value: number, offset: number, size: number) =>
      header.write(value.toString(8).padStart(size - 1, "0") + "\0", offset, size, "ascii");
    header.write(path, 0, 100, "utf8");
    octal(0o644, 100, 8);
    octal(0, 108, 8);
    octal(0, 116, 8);
    octal(body.length, 124, 12);
    octal(Math.floor(Date.now() / 1000), 136, 12);
    header.fill(" ", 148, 156);
    header.write("0", 156, 1, "ascii");
    header.write("ustar\u000000", 257, 8, "ascii");
    octal(header.reduce((sum, byte) => sum + byte, 0), 148, 7);
    blocks.push(header, body, Buffer.alloc((512 - (body.length % 512)) % 512));
  }
  blocks.push(Buffer.alloc(1024));
  return gzipSync(Buffer.concat(blocks));
}
