/**
 * Whether onion (Tor) nodes are counted, site-wide. Off by default: a node
 * that listens on both an IP and an onion address is two rows, and the two
 * cannot be linked, so including them counts some nodes twice.
 *
 * The choice is kept in a cookie rather than localStorage so the server
 * renders the numbers the visitor asked for. useState shares it between the
 * toggle and the page that fetches with it.
 */
const ON = 'yes'

export function useIncludeTor() {
  const cookie = useCookie<string | null>('includeTor', { maxAge: 60 * 60 * 24 * 365, sameSite: 'lax', path: '/' })
  const state = useState('includeTor', () => cookie.value === ON)

  const includeTor = computed({
    get: () => state.value,
    set: (on: boolean) => {
      state.value = on
      cookie.value = on ? ON : null
    },
  })
  /** spread into an API query: `tor=1` when onion nodes are included */
  const torQuery = computed(() => (state.value ? { tor: '1' } : {}))

  return { includeTor, torQuery }
}
