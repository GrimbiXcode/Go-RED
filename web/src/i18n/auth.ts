/** The strings of the sign-in dialog, which the editor and the dashboards share. */
export const authEn = {
  title: 'Sign in',
  text: 'This Go-RED server requires an access token. Enter the token it was started with (-auth-token or GORED_AUTH_TOKEN).',
  placeholder: 'Access token',
  submit: 'Continue',
  loginText: 'Sign in with your Go-RED user name and password.',
  username: 'User name',
  password: 'Password',
  loginFailed: 'Wrong user name or password.',
  loginError: 'Signing in failed. Try again in a moment.',
  useToken: 'Use an access token',
  useLogin: 'Sign in with a user name',
  signedInAs: 'Signed in as {{user}}',
  signOut: 'Sign out',
};

export const authDe: typeof authEn = {
  title: 'Anmelden',
  text: 'Dieser Go-RED-Server verlangt ein Zugriffstoken. Gib das Token ein, mit dem er gestartet wurde (-auth-token oder GORED_AUTH_TOKEN).',
  placeholder: 'Zugriffstoken',
  submit: 'Weiter',
  loginText: 'Melde dich mit deinem Go-RED-Benutzernamen und Passwort an.',
  username: 'Benutzername',
  password: 'Passwort',
  loginFailed: 'Benutzername oder Passwort ist falsch.',
  loginError: 'Die Anmeldung ist fehlgeschlagen. Versuche es gleich noch einmal.',
  useToken: 'Mit Zugriffstoken anmelden',
  useLogin: 'Mit Benutzernamen anmelden',
  signedInAs: 'Angemeldet als {{user}}',
  signOut: 'Abmelden',
};
