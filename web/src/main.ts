import { mount } from 'svelte'
import App from './App.svelte'
import './app.css'
import './lib/native'

mount(App, { target: document.getElementById('app')! })
