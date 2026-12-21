/** @type {import('tailwindcss').Config} */
module.exports = {
  content: ['./src/**/*.{js,ts,jsx,tsx,mdx}'],
  darkMode: 'class',
  theme: {
    extend: {
      colors: {
        paper: 'rgb(var(--paper) / <alpha-value>)',
        panel: 'rgb(var(--panel) / <alpha-value>)',
        ink: 'rgb(var(--ink) / <alpha-value>)',
        muted: 'rgb(var(--muted) / <alpha-value>)',
        line: 'rgb(var(--line) / <alpha-value>)',
        clay: 'rgb(var(--clay) / <alpha-value>)',
        'clay-soft': 'rgb(var(--clay-soft) / <alpha-value>)',
        sage: 'rgb(var(--sage) / <alpha-value>)',
        danger: 'rgb(var(--danger) / <alpha-value>)',
      },
      fontFamily: {
        serif: ['"Noto Serif SC"', '"Source Han Serif SC"', '"Songti SC"', 'STSong', 'serif'],
        times: ['"Times New Roman"', 'Times', 'serif'],
      },
      boxShadow: {
        soft: '0 18px 50px rgba(72, 48, 28, 0.08)',
        float: '0 24px 70px rgba(72, 48, 28, 0.14)',
      },
      animation: {
        'fade-up': 'fadeUp 420ms ease-out both',
        'soft-pulse': 'softPulse 1.8s ease-in-out infinite',
      },
      keyframes: {
        fadeUp: {
          from: { opacity: '0', transform: 'translateY(10px)' },
          to: { opacity: '1', transform: 'translateY(0)' },
        },
        softPulse: {
          '0%, 100%': { opacity: '0.35' },
          '50%': { opacity: '1' },
        },
      },
    },
  },
  plugins: [],
};

