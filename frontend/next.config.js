/** @type {import('next').NextConfig} */
const nextConfig = {
  reactStrictMode: true,
  poweredByHeader: false,
  async rewrites() {
    const backendOrigin = (process.env.INTERNAL_API_URL || 'http://127.0.0.1:28895').replace(
      /\/$/,
      ''
    );

    return [
      {
        source: '/api/:path*',
        destination: `${backendOrigin}/api/:path*`,
      },
    ];
  },
};

module.exports = nextConfig;

