import type { NextConfig } from "next";

const internalAPIOrigin = (process.env.FITLOG_API_INTERNAL_URL ?? "http://localhost:8080").replace(/\/$/, "");

const nextConfig: NextConfig = {
  output: "standalone",
  // Local and standalone rewrites must forward the complete multipart upload.
  // Production Caddy streams /api/* directly to Go, which enforces the limit.
  experimental: { middlewareClientMaxBodySize: "251mb", proxyTimeout: 180_000 },
  reactStrictMode: true,
  async rewrites() {
    return [{ source: "/api/:path*", destination: `${internalAPIOrigin}/api/:path*` }];
  },
};

export default nextConfig;
