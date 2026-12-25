// Failure is an answer that is not what was asked for, or no answer at all.
export class Failure extends Error {
  constructor(status, body, retryAfter) {
    const e = body?.error ?? {};
    super(e.message ?? `Loom answered with status ${status}.`);
    this.status = status;
    this.code = e.code ?? '';
    this.fields = e.details ?? [];
    this.attempts = e.attempts ?? [];
    this.retryAfter = retryAfter;
  }
}

// API talks to the Loom that served this page.
export class API {
  constructor(token, tenant, onRejected) {
    this.token = token;
    this.tenant = tenant;
    this.onRejected = onRejected;
    this.skew = 0; // how far Loom's clock is ahead of this one, in ms
  }

  now() {
    return Date.now() + this.skew;
  }

  async call(method, path, body) {
    const headers = { Authorization: `Bearer ${this.token}` };
    if (this.tenant) headers['X-Loom-Tenant'] = this.tenant;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    let res;
    try {
      res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: 'no-store', credentials: 'omit' });
    } catch {
      throw new Failure(0, { error: { code: 'offline', message: 'Loom cannot be reached. Check that it is running.' } });
    }
    // The header has whole seconds only, so small differences mean nothing.
    const skew = Date.parse(res.headers.get('Date')) - Date.now();
    this.skew = Math.abs(skew) > 2000 ? skew : 0;
    const data = res.status === 204 ? null : await res.json().catch(() => null);
    if (res.ok) return data;
    const failure = new Failure(res.status, data, Number(res.headers.get('Retry-After')));
    if (res.status === 401) this.onRejected(failure);
    throw failure;
  }

  get = (path) => this.call('GET', path);
  post = (path, body) => this.call('POST', path, body);
  put = (path, body) => this.call('PUT', path, body);
  patch = (path, body) => this.call('PATCH', path, body);
  delete = (path) => this.call('DELETE', path);
}

const seg = encodeURIComponent;
export const url = {
  me: '/admin/v1/me',
  services: '/admin/v1/services',
  service: (s) => `/admin/v1/services/${seg(s)}`,
  status: (s) => `/admin/v1/services/${seg(s)}/status`,
  keys: (s) => `/admin/v1/services/${seg(s)}/keys`,
  key: (s, k) => `/admin/v1/services/${seg(s)}/keys/${seg(k)}`,
  operations: (s) => `/admin/v1/services/${seg(s)}/operations`,
  operation: (s, o) => `/admin/v1/services/${seg(s)}/operations/${seg(o)}`,
  callers: '/admin/v1/callers',
  caller: (c) => `/admin/v1/callers/${seg(c)}`,
  route: '/v1/route',
};
