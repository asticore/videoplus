import { mount } from 'svelte'
import App from './App.svelte'
import './app.css'
import './lib/native'
import { applyTheme } from './lib/theme'

applyTheme()

mount(App, { target: document.getElementById('app')! })
